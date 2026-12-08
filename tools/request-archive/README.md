# Request archive tools (fork-only)

The gateway uploads every request to `<bucket>/<prefix>dt=YYYY-MM-DD/hour=HH/*.jsonl.zst`
(admin page: Backups → Request archive; default prefix `request-archive/`, 90 days).
Each line is one request: metadata, parsed Codex turn metadata (`turn`), redacted
headers, and the body as `body` (JSON), `body_text` or `body_b64`.

Needs Python 3.9+ (standard library only) and the `zstd` command.

```bash
export ARCHIVE_S3_ENDPOINT=https://<s3-endpoint> ARCHIVE_S3_REGION=<region> \
       ARCHIVE_S3_BUCKET=<bucket> ARCHIVE_S3_ACCESS_KEY_ID=... ARCHIVE_S3_SECRET_ACCESS_KEY=...
python3 archive_s3.py ls    --from 2026-12-01 --to 2026-12-07
python3 archive_s3.py fetch --from 2026-12-01 --to 2026-12-07 --out cache
python3 analyze.py cache --from 2026-12-01 --to 2026-12-07 \
  --json result.json --csv users.csv --html report.html
```

`analyze.py` keeps Codex requests only (official Codex client, or a request that
carries Codex turn metadata) and reports, per user and overall:

- high-AI session ratio: share of sessions whose AI share (1 − human requests /
  counted requests) is above 50%; "unsure" never counts as human, and a second
  ratio shows the result if it did;
- the client × thread_source × turn_trigger × subagent_kind × request_kind
  combinations, to check the classification table against real traffic.

The classification rules live in `codex_turns.py`.

Join with billing: for HTTP requests `usage_logs.request_id = 'client:' || client_request_id`.
WebSocket turns are archived per frame (`transport = ws`, `ws_turn`); their usage
rows use the upstream response id, so join those by user and time.
