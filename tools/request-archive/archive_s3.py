#!/usr/bin/env python3
"""Download sub2api request-archive objects from S3 (standard library only).

Configuration comes from the environment:
  ARCHIVE_S3_ENDPOINT        e.g. https://s3.us-west-1.amazonaws.com or http://127.0.0.1:39000
  ARCHIVE_S3_REGION          default us-east-1
  ARCHIVE_S3_BUCKET          required
  ARCHIVE_S3_ACCESS_KEY_ID / ARCHIVE_S3_SECRET_ACCESS_KEY   required
  ARCHIVE_S3_PREFIX          default request-archive/
  ARCHIVE_S3_PATH_STYLE      default 1 (set 0 for virtual-hosted buckets)

Usage:
  archive_s3.py fetch --from 2026-12-01 --to 2026-12-07 --out ./cache
  archive_s3.py ls --from 2026-12-07
Objects keep their key layout under --out; files already present with the same size are skipped.
"""
import argparse
import datetime as dt
import hashlib
import hmac
import os
import sys
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET

EMPTY_SHA256 = hashlib.sha256(b"").hexdigest()


class S3:
    def __init__(self):
        env = os.environ
        self.endpoint = env.get("ARCHIVE_S3_ENDPOINT", "https://s3.amazonaws.com").rstrip("/")
        self.region = env.get("ARCHIVE_S3_REGION", "us-east-1")
        self.bucket = env["ARCHIVE_S3_BUCKET"]
        self.key_id = env["ARCHIVE_S3_ACCESS_KEY_ID"]
        self.secret = env["ARCHIVE_S3_SECRET_ACCESS_KEY"]
        self.path_style = env.get("ARCHIVE_S3_PATH_STYLE", "1") != "0"

    def _url(self, key, query):
        parsed = urllib.parse.urlsplit(self.endpoint)
        host = parsed.netloc if self.path_style else f"{self.bucket}.{parsed.netloc}"
        path = f"/{self.bucket}/{key}" if self.path_style else f"/{key}"
        path = urllib.parse.quote(path, safe="/-_.~")
        qs = "&".join(
            f"{urllib.parse.quote(k, safe='-_.~')}={urllib.parse.quote(v, safe='-_.~')}"
            for k, v in sorted(query.items())
        )
        return parsed.scheme, host, path, qs

    def request(self, key="", query=None):
        scheme, host, path, qs = self._url(key, query or {})
        now = dt.datetime.now(dt.timezone.utc)
        amz_date, day = now.strftime("%Y%m%dT%H%M%SZ"), now.strftime("%Y%m%d")
        headers = {"host": host, "x-amz-content-sha256": EMPTY_SHA256, "x-amz-date": amz_date}
        signed = ";".join(sorted(headers))
        canonical = "\n".join([
            "GET", path, qs,
            "".join(f"{k}:{headers[k]}\n" for k in sorted(headers)),
            signed, EMPTY_SHA256,
        ])
        scope = f"{day}/{self.region}/s3/aws4_request"
        to_sign = "\n".join(["AWS4-HMAC-SHA256", amz_date, scope, hashlib.sha256(canonical.encode()).hexdigest()])
        k = ("AWS4" + self.secret).encode()
        for part in (day, self.region, "s3", "aws4_request"):
            k = hmac.new(k, part.encode(), hashlib.sha256).digest()
        signature = hmac.new(k, to_sign.encode(), hashlib.sha256).hexdigest()
        req = urllib.request.Request(f"{scheme}://{host}{path}" + (f"?{qs}" if qs else ""))
        for name, value in headers.items():
            if name != "host":
                req.add_header(name, value)
        req.add_header("Authorization",
                       f"AWS4-HMAC-SHA256 Credential={self.key_id}/{scope}, SignedHeaders={signed}, Signature={signature}")
        return urllib.request.urlopen(req, timeout=120)

    def list(self, prefix, delimiter=None):
        """Yield ("key", key, size) and ("prefix", prefix, 0) entries."""
        token = None
        while True:
            query = {"list-type": "2", "prefix": prefix}
            if delimiter:
                query["delimiter"] = delimiter
            if token:
                query["continuation-token"] = token
            with self.request("", query) as resp:
                root = ET.fromstring(resp.read())
            for el in root.iter():
                el.tag = el.tag.split("}", 1)[-1]
            for item in root.findall("Contents"):
                yield "key", item.findtext("Key"), int(item.findtext("Size") or 0)
            for item in root.findall("CommonPrefixes"):
                yield "prefix", item.findtext("Prefix"), 0
            if root.findtext("IsTruncated") != "true":
                return
            token = root.findtext("NextContinuationToken")


def days_between(start, end):
    day = start
    while day <= end:
        yield day
        day += dt.timedelta(days=1)


def selected_keys(s3, prefix, start, end):
    for day in days_between(start, end):
        for kind, key, size in s3.list(f"{prefix}dt={day.isoformat()}/"):
            if kind == "key" and key.endswith(".jsonl.zst"):
                yield key, size


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("command", choices=["ls", "fetch"])
    parser.add_argument("--from", dest="start", required=True, type=dt.date.fromisoformat)
    parser.add_argument("--to", dest="end", type=dt.date.fromisoformat)
    parser.add_argument("--out", default="cache")
    args = parser.parse_args()
    end = args.end or args.start
    s3 = S3()
    prefix = os.environ.get("ARCHIVE_S3_PREFIX", "request-archive/")
    total = fetched = 0
    for key, size in selected_keys(s3, prefix, args.start, end):
        total += size
        if args.command == "ls":
            print(f"{size:>12}  {key}")
            continue
        path = os.path.join(args.out, key)
        if os.path.exists(path) and os.path.getsize(path) == size:
            continue
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with s3.request(key) as resp, open(path + ".part", "wb") as fh:
            while chunk := resp.read(1 << 20):
                fh.write(chunk)
        os.replace(path + ".part", path)
        fetched += 1
    print(f"{args.command}: {total} bytes listed, {fetched} objects downloaded", file=sys.stderr)


if __name__ == "__main__":
    main()
