#!/usr/bin/env python3
"""Read-only OSC-409 operator telemetry. Prints samples; never opens runner DB access."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import time
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parent))
from hot_receipt_fixture import quote, validate_manifest


def receipt_query(ids, since, fixture_digests):
    population = ','.join(quote(value) for value in ids)
    excluded = ','.join(quote(value) for value in fixture_digests)
    return f"""SELECT history_id,COUNT(*)
FROM AM_AlertHistoryWriteReceipt FORCE INDEX (ix_AM_AlertHistoryWriteReceipt_created_at)
WHERE created_at >= {quote(since)} AND history_id IN ({population})
AND state='complete' AND managed_execution_id IS NULL
AND request_digest NOT IN ({excluded}) GROUP BY history_id;"""


def count_rows(ids, existing, counted):
    if len(existing) != len(ids) or set(existing) != set(ids):
        raise ValueError('pinned firing History population changed')
    counts = {ident: 0 for ident in ids}
    for line in counted:
        ident, raw = line.split('\t')
        if ident not in counts or int(raw) < 0:
            raise ValueError('invalid receipt count')
        counts[ident] = int(raw)
    return [{'historyId': ident, 'completed': counts[ident]} for ident in ids]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('manifest', type=Path)
    parser.add_argument('--defaults-extra-file', required=True, type=Path)
    parser.add_argument('--database', default='oscar')
    parser.add_argument('--expected-db-host', required=True)
    parser.add_argument('--confirm-isolated-target', required=True)
    parser.add_argument('--duration', type=int, default=21720)
    parser.add_argument('--explain', action='store_true', help='Print the bounded receipt query plan, then exit')
    args = parser.parse_args()
    manifest = json.loads(args.manifest.read_text())
    validate_manifest(manifest)
    if args.confirm_isolated_target != manifest['targetHost'] or not 10 <= args.duration <= 25200:
        raise ValueError('invalid isolated target or duration')
    controls = manifest.get('controls', [])
    if len(controls) != 10:
        raise ValueError('exact ten-control population is required')
    rows = manifest['rows'] + controls
    ids = [row['historyId'] for row in rows]
    if len(set(ids)) != len(ids) or any(str(uuid.UUID(value)) != value for value in ids):
        raise ValueError('invalid or duplicate History IDs')
    for index, row in enumerate(rows):
        if row.get('token') != f"ct-{manifest['runId']}-{index}" or row['token'] not in row.get('alertKey', ''):
            raise ValueError('foreign receipt population')
    credentials = args.defaults_extra_file.resolve()
    mode = credentials.stat()
    if not stat.S_ISREG(mode.st_mode) or mode.st_uid != os.getuid() or stat.S_IMODE(mode.st_mode) & 0o077:
        raise ValueError('mysql defaults file must be owned by this user and owner-only')
    if not re.fullmatch(r'[A-Za-z0-9_]+', args.database):
        raise ValueError('invalid database')

    def query(sql):
        result = subprocess.run(['mysql', f'--defaults-extra-file={credentials}', '--batch',
                                 '--skip-column-names', '--raw', f'--database={args.database}'],
                                input='SET SESSION MAX_EXECUTION_TIME=8000;\n'+sql,
                                capture_output=True, text=True, timeout=10)
        if result.returncode:
            raise RuntimeError('receipt query failed; inspect target privately')
        return result.stdout.strip().splitlines()

    host, since = query('SELECT @@hostname,UTC_TIMESTAMP(6);')[0].split('\t')
    if host != args.expected_db_host:
        raise ValueError('database host does not match isolated target')
    digests = [hashlib.sha256(f"corrtest/OSC-409/{manifest['runId']}/{ident}".encode()).hexdigest() for ident in ids]
    counts_sql = receipt_query(ids, since, digests)
    if args.explain:
        print('\n'.join(query('EXPLAIN '+counts_sql)))
        return
    population = ','.join(quote(value) for value in ids)
    deadline = time.monotonic()+args.duration
    sequence = 0
    while time.monotonic() < deadline:
        started = time.monotonic()
        existing = query(f"SELECT ID FROM AM_AlertHistory WHERE ID IN ({population}) AND status='firing' AND resolved_at IS NULL;")
        counts = count_rows(ids, existing, query(counts_sql))
        host, captured = query('SELECT @@hostname,UTC_TIMESTAMP(6);')[0].split('\t')
        uptime = int(query("SHOW GLOBAL STATUS LIKE 'Uptime';")[0].split('\t')[1])
        if host != args.expected_db_host:
            raise ValueError('database identity changed')
        sequence += 1
        stamp = lambda value: datetime.fromisoformat(value).replace(tzinfo=timezone.utc).isoformat()
        print(json.dumps({'runId': manifest['runId'], 'targetHost': manifest['targetHost'],
                          'databaseHost': host, 'databaseUptime': uptime, 'sequence': sequence,
                          'since': stamp(since), 'capturedAt': stamp(captured),
                          'queryMillis': round((time.monotonic()-started)*1000), 'rows': counts}), flush=True)
        time.sleep(max(0, 10-(time.monotonic()-started)))


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.TimeoutExpired) as error:
        print(f'Receipt collection stopped: {error}', file=sys.stderr)
        sys.exit(1)
