#!/usr/bin/env python3
"""High-AI session ratio and turn-metadata combinations from request-archive objects.

Reads <prefix>dt=YYYY-MM-DD/hour=HH/*.jsonl.zst files (as downloaded by
archive_s3.py), keeps Codex requests only, and classifies each request as
human / ai / unsure / excluded (see codex_turns.py).

Per session (Codex session_id; sub-agents share it):
  ai_share = 1 - human_requests / counted_requests      (counted = not excluded)
  high_ai  = ai_share > 0.5
Unsure requests never count as human; the "if unsure were human" columns show
how much the result depends on them.

Usage:
  analyze.py CACHE_DIR [--from 2026-12-01] [--to 2026-12-07] [--json out.json] [--csv users.csv] [--html report.html]
Needs the zstd command line tool.
"""
import argparse
import collections
import csv
import datetime as dt
import json
import os
import re
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import codex_turns as ct  # noqa: E402

DAY_DIR = re.compile(r"dt=(\d{4}-\d{2}-\d{2})$")


def day_dirs(root, start, end):
    found = []
    for dirpath, dirnames, _ in os.walk(root):
        m = DAY_DIR.search(dirpath)
        if m:
            day = dt.date.fromisoformat(m.group(1))
            if (not start or day >= start) and (not end or day <= end):
                found.append((day, dirpath))
            dirnames[:] = [d for d in dirnames if d.startswith("hour=")]
    return sorted(found)


def iter_lines(path):
    proc = subprocess.Popen(["zstd", "-dc", path], stdout=subprocess.PIPE)
    try:
        for line in proc.stdout:
            yield line
    finally:
        proc.stdout.close()
        if proc.wait() != 0:
            print(f"warning: zstd failed on {path}", file=sys.stderr)


def header(record, name):
    for key, values in (record.get("headers") or {}).items():
        if key.lower() == name and values:
            return values[0]
    return ""


def slim(record):
    """Keep only what the analysis needs; bodies can be megabytes."""
    turn = record.get("turn") or {}
    session = turn.get("session_id") or header(record, "session_id") or header(record, "session-id")
    return {
        "ts": record.get("ts", ""),
        "user_id": record.get("user_id"),
        "api_key_id": record.get("api_key_id"),
        "status": record.get("status") or 0,
        "transport": record.get("transport"),
        "path": record.get("path"),
        "client": ct.client_family(record),
        "codex_client": record.get("codex_client"),
        "session": session or "",
        "turn": turn,
    }


def load_day(dirpath):
    rows, bad = [], 0
    for hour_dir in sorted(os.listdir(dirpath)):
        full = os.path.join(dirpath, hour_dir)
        if not os.path.isdir(full):
            continue
        for name in sorted(os.listdir(full)):
            if not name.endswith(".jsonl.zst"):
                continue
            for line in iter_lines(os.path.join(full, name)):
                try:
                    record = json.loads(line)
                except ValueError:
                    bad += 1
                    continue
                if ct.is_codex(record):
                    rows.append(slim(record))
    rows.sort(key=lambda r: r["ts"])
    return rows, bad

def analyze(days):
    sessions = collections.defaultdict(collections.Counter)  # (user, session) -> label counts
    combos = collections.defaultdict(collections.Counter)    # combination -> label counts
    totals = collections.Counter()
    seen_turns = set()  # carried across days so turns crossing midnight stay correct
    bad_lines = 0
    for _, dirpath in days:
        rows, bad = load_day(dirpath)
        bad_lines += bad
        for row, label in ct.classify_rows(rows, seen_turns):
            turn = row["turn"]
            totals[label] += 1
            if row["status"] >= 400:
                totals["status_4xx_5xx"] += 1
            combo = (row["client"], turn.get("thread_source") or "", turn.get("turn_trigger") or "",
                     turn.get("subagent_kind") or "", turn.get("request_kind") or "")
            combos[combo][label] += 1
            if label != ct.EXCLUDED and row["session"]:
                sessions[(row["user_id"], row["session"])][label] += 1
            elif label != ct.EXCLUDED:
                totals["no_session"] += 1
    return sessions, combos, totals, bad_lines


def summarize(sessions):
    users = collections.defaultdict(lambda: collections.Counter())
    for (user, _), counts in sessions.items():
        counted = counts[ct.HUMAN] + counts[ct.AI] + counts[ct.UNSURE]
        if counted == 0:
            continue
        ai_share = 1 - counts[ct.HUMAN] / counted
        ai_share_lenient = 1 - (counts[ct.HUMAN] + counts[ct.UNSURE]) / counted
        for key in (user, "ALL"):
            u = users[key]
            u["sessions"] += 1
            u["requests"] += counted
            u["human"] += counts[ct.HUMAN]
            u["ai"] += counts[ct.AI]
            u["unsure"] += counts[ct.UNSURE]
            u["high_ai_sessions"] += ai_share > 0.5
            u["high_ai_sessions_if_unsure_human"] += ai_share_lenient > 0.5
            u["sessions_with_unsure"] += counts[ct.UNSURE] > 0
    out = []
    for user, u in users.items():
        out.append({
            "user_id": user,
            "sessions": u["sessions"],
            "high_ai_sessions": u["high_ai_sessions"],
            "high_ai_ratio": round(u["high_ai_sessions"] / u["sessions"], 4),
            "high_ai_ratio_if_unsure_human": round(u["high_ai_sessions_if_unsure_human"] / u["sessions"], 4),
            "sessions_with_unsure": u["sessions_with_unsure"],
            "requests": u["requests"], "human": u["human"], "ai": u["ai"], "unsure": u["unsure"],
        })
    out.sort(key=lambda r: (r["user_id"] != "ALL", -r["sessions"]))
    return out


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("cache")
    parser.add_argument("--from", dest="start", type=dt.date.fromisoformat)
    parser.add_argument("--to", dest="end", type=dt.date.fromisoformat)
    parser.add_argument("--json")
    parser.add_argument("--csv")
    parser.add_argument("--html")
    args = parser.parse_args()

    days = day_dirs(args.cache, args.start, args.end)
    if not days:
        sys.exit(f"no dt=YYYY-MM-DD folders under {args.cache}")
    sessions, combos, totals, bad = analyze(days)
    users = summarize(sessions)
    combo_rows = [
        {"client": c[0], "thread_source": c[1], "turn_trigger": c[2], "subagent_kind": c[3], "request_kind": c[4],
         "requests": sum(v.values()), **{k: v[k] for k in (ct.HUMAN, ct.AI, ct.UNSURE, ct.EXCLUDED)}}
        for c, v in combos.items()
    ]
    combo_rows.sort(key=lambda r: -r["requests"])
    result = {"days": [d.isoformat() for d, _ in days], "totals": dict(totals), "bad_lines": bad,
              "users": users, "combinations": combo_rows}

    overall = next((u for u in users if u["user_id"] == "ALL"), None)
    print(f"days {result['days'][0]} .. {result['days'][-1]}, requests by label: {dict(totals)}")
    if overall:
        print(f"sessions {overall['sessions']}, high-AI {overall['high_ai_sessions']} "
              f"({overall['high_ai_ratio']:.1%}; {overall['high_ai_ratio_if_unsure_human']:.1%} if unsure counted as human)")
    print(f"{len(combo_rows)} turn-metadata combinations; top ones:")
    for r in combo_rows[:10]:
        print(f"  {r['requests']:>7}  {r['client']} | {r['thread_source'] or '-'} | {r['turn_trigger'] or '-'} | "
              f"{r['subagent_kind'] or '-'} | {r['request_kind'] or '-'}  -> human {r['human']} ai {r['ai']} unsure {r['unsure']}")

    if args.json:
        with open(args.json, "w") as fh:
            json.dump(result, fh, ensure_ascii=False, indent=1)
    if args.csv:
        with open(args.csv, "w", newline="") as fh:
            writer = csv.DictWriter(fh, fieldnames=list(users[0].keys()) if users else ["user_id"])
            writer.writeheader()
            writer.writerows(users)
    if args.html:
        import report
        report.write(args.html, result)


if __name__ == "__main__":
    main()
