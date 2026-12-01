#!/usr/bin/env python3
"""OSC-409 operator-only isolated-target fixture; never invoked by CorrTest service."""
import argparse
import hashlib
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import uuid


def quote(value):
    # Hex literals avoid sql_mode-dependent escaping of operator-provided strings.
    return "CONVERT(X'" + value.encode().hex() + "' USING utf8mb4) COLLATE utf8mb4_unicode_ci"


def validate_manifest(m):
    run = m.get('runId', '')
    if not re.fullmatch(r'crt_[A-Za-z0-9_-]{1,76}', run):
        raise ValueError('invalid CorrTest run ID')
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9.:-]{0,252}', m.get('targetHost', '')):
        raise ValueError('invalid target host')
    rows = m.get('rows', [])
    if len(rows) not in (1, 10, 100):
        raise ValueError('manifest requires 1, 10 or 100 hot History rows')
    seen = set()
    for i, row in enumerate(rows):
        ident = str(uuid.UUID(row['historyId']))
        if ident != row['historyId'] or ident in seen:
            raise ValueError('invalid or duplicate History ID')
        seen.add(ident)
        if row.get('token') != f'ct-{run}-{i}':
            raise ValueError('foreign fixture token')
        for key in ('fingerprint', 'alertName', 'alertKey'):
            if not isinstance(row.get(key), str) or not 1 <= len(row[key]) <= 250:
                raise ValueError('missing fixture identity')
        if row['token'] not in row['alertKey']:
            raise ValueError('fixture key does not contain its ownership token')


def verify_rows(query, manifest):
    for row in manifest['rows']:
        sql = f"""SELECT COUNT(*) FROM AM_AlertHistory h WHERE h.ID={quote(row['historyId'])}
 AND h.fingerprint={quote(row['fingerprint'])} AND h.alertname={quote(row['alertName'])}
 AND h.status='firing' AND h.resolved_at IS NULL AND h.resolution_mode IN ('trap_clear','manual')
 AND EXISTS (SELECT 1 FROM AM_AlertHistoryLabel l WHERE l.AlertHistoryID=h.ID
 AND l.Label='alert_key' AND l.Value={quote(row['alertKey'])})
 AND NOT EXISTS (SELECT 1 FROM AM_ManagedReceiverEpisode e WHERE e.history_id=h.ID OR e.clear_history_id=h.ID)
 AND NOT EXISTS (SELECT 1 FROM AM_AlertHistoryWriteReceipt r WHERE r.history_id=h.ID AND r.managed_execution_id IS NOT NULL);"""
        if query(sql).strip() != '1':
            raise ValueError('fixture row is missing, changed, resolved or managed; no further seeding permitted')
    # Works on both the old schema and OSC-408; true ownership must also fail closed.
    present = query("SELECT COUNT(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='AM_AlertHistory' AND COLUMN_NAME='managed_owned';").strip()
    if present == '1':
        ids = ','.join(quote(r['historyId']) for r in manifest['rows'])
        if query(f'SELECT COUNT(*) FROM AM_AlertHistory WHERE ID IN ({ids}) AND managed_owned<>0;').strip() != '0':
            raise ValueError('managed History cannot be used as an ordinary fixture')


def receipt_id(run, history, index):
    return str(uuid.uuid5(uuid.NAMESPACE_URL, f'corrtest/OSC-409/{run}/{history}/{index}'))



def seed_resolved_predecessor(query, run, row):
    ident = receipt_id(run, row['historyId'], 'predecessor')
    old = 'DATE_SUB(COALESCE(h.first_occurrence,h.startsAt,h.created_at),INTERVAL 1 DAY)'
    query(f"""INSERT INTO AM_AlertHistory
 (ID,fingerprint,alertname,status,severity,original_severity,startsAt,endsAt,
 occurrence_count,first_occurrence,last_occurrence,resolved_at,episode_number,
 resolution_mode,resolution_source,created_at,modified_at,
 policy_distinct_occurrence_count,policy_count_verified,manual_resend_count)
 SELECT {quote(ident)},h.fingerprint,h.alertname,'resolved','cleared',h.original_severity,{old},{old},
 1,{old},{old},{old},0,h.resolution_mode,'corrtest_fixture',{old},{old},0,0,0
 FROM AM_AlertHistory h LEFT JOIN AM_AlertHistory previous ON previous.ID={quote(ident)}
 WHERE h.ID={quote(row['historyId'])} AND previous.ID IS NULL;""")
    if query(f"SELECT COUNT(*) FROM AM_AlertHistory WHERE ID={quote(ident)} AND fingerprint={quote(row['fingerprint'])} AND status='resolved' AND resolution_source='corrtest_fixture';").strip() != '1':
        raise ValueError('resolved predecessor does not match this fixture')
    return ident


def seed_population(query, run, history, count):
    digest = hashlib.sha256(f'corrtest/OSC-409/{run}/{history}'.encode()).hexdigest()
    scope = 'history_id IS NULL' if history is None else f'history_id={quote(history)}'
    existing = int(query(f'SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt WHERE {scope} AND request_digest={quote(digest)};').strip())
    if existing >= count:
        return
    history_sql = 'NULL' if history is None else quote(history)
    for start in range(0, count, 1000):
        values = ','.join(f"({quote(receipt_id(run, history, i))},{quote(digest)},{history_sql},'complete','{'skipped' if history is None else 'updated'}',DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 1 DAY))" for i in range(start, min(start + 1000, count)))
        query('INSERT INTO AM_AlertHistoryWriteReceipt (delivery_id,request_digest,history_id,state,disposition,created_at) VALUES ' + values + ' ON DUPLICATE KEY UPDATE delivery_id=delivery_id;')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('manifest', type=Path)
    parser.add_argument('--defaults-extra-file', required=True, type=Path)
    parser.add_argument('--database', default='oscar')
    parser.add_argument('--expected-db-host', required=True, help='Exact SELECT @@hostname result, independently checked on the isolated target')
    parser.add_argument('--confirm-isolated-target', required=True, help='Must equal the manifest targetHost')
    parser.add_argument('--writers-stopped', action='store_true')
    parser.add_argument('--snapshot', action='store_true', help='Read-only DB lock counters for before/after evidence; does not seed')
    parser.add_argument('--apply', action='store_true', help='Without this, validate only; no receipt inserts')
    parser.add_argument('--per-history', type=int, default=55000)
    parser.add_argument('--background', type=int, default=2000000, help='Synthetic NULL-history receipts; 0 to 5 million')
    args = parser.parse_args()
    manifest = json.loads(args.manifest.read_text())
    validate_manifest(manifest)
    if args.confirm_isolated_target != manifest['targetHost'] or (not args.snapshot and not args.writers_stopped):
        raise ValueError('explicit isolated-target and stopped-writer confirmations required')
    if not 55000 <= args.per_history <= 100000 or not 0 <= args.background <= 5000000:
        raise ValueError('fixture bounds exceeded')
    credentials = args.defaults_extra_file.resolve()
    mode = credentials.stat()
    if not stat.S_ISREG(mode.st_mode) or mode.st_uid != os.getuid() or stat.S_IMODE(mode.st_mode) & 0o077:
        raise ValueError('mysql defaults file must be an owner-only regular file owned by this user')
    if not re.fullmatch(r'[A-Za-z0-9_]+', args.database):
        raise ValueError('invalid database name')

    def query(sql):
        result = subprocess.run(['mysql', f'--defaults-extra-file={credentials}', '--batch', '--skip-column-names', '--raw', f'--database={args.database}'], input='SET SESSION innodb_lock_wait_timeout=5;\n'+sql, text=True, capture_output=True, timeout=120)
        if result.returncode:
            # mysql stderr may contain connection details; never retain it in evidence.
            raise RuntimeError('mysql operation failed; inspect the target privately; partial fixture may remain and is rerunnable')
        return result.stdout.strip()

    if query('SELECT @@hostname;') != args.expected_db_host:
        raise ValueError('connected database host does not match expected isolated target')
    if args.snapshot:
        if args.apply:
            raise ValueError('--snapshot and --apply are mutually exclusive')
        values = query("SHOW GLOBAL STATUS WHERE Variable_name IN ('Innodb_deadlocks','Innodb_row_lock_waits','Innodb_row_lock_time','Innodb_row_lock_current_waits','Uptime');")
        counters = dict(line.split('\t', 1) for line in values.splitlines())
        print(json.dumps({'runId': manifest['runId'], 'targetHost': manifest['targetHost'], 'databaseHost': args.expected_db_host, 'at': datetime.now(timezone.utc).isoformat(), 'counters': {k: int(v) for k, v in counters.items()}}, indent=2))
        return
    verify_rows(query, manifest)
    if not args.apply:
        print(json.dumps({'validated': True, 'runId': manifest['runId'], 'writes': False}))
        return
    resolved = {}
    for row in manifest['rows']:
        seed_population(query, manifest['runId'], row['historyId'], args.per_history)
        predecessor = seed_resolved_predecessor(query, manifest['runId'], row)
        seed_population(query, manifest['runId'], predecessor, args.per_history)
        resolved[row['historyId']] = predecessor
    seed_population(query, manifest['runId'], None, args.background)
    verify_rows(query, manifest)
    background_digest = hashlib.sha256(f"corrtest/OSC-409/{manifest['runId']}/{None}".encode()).hexdigest()
    background_count = int(query(f'SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt WHERE history_id IS NULL AND request_digest={quote(background_digest)};'))
    if background_count < args.background:
        raise ValueError('background fixture verification failed')
    evidence = {'runId': manifest['runId'], 'targetHost': manifest['targetHost'], 'rows': [], 'resolvedRows': [], 'backgroundReceipts': background_count, 'databaseHost': args.expected_db_host, 'synthetic': True}
    for row in manifest['rows']:
        count = int(query(f"SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt WHERE history_id={quote(row['historyId'])} AND managed_execution_id IS NULL;"))
        if count < args.per_history:
            raise ValueError('receipt population verification failed')
        evidence['rows'].append({'historyId': row['historyId'], 'receipts': count})
        predecessor = resolved[row['historyId']]
        resolved_count = int(query(f"SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt WHERE history_id={quote(predecessor)} AND managed_execution_id IS NULL;"))
        if resolved_count < args.per_history:
            raise ValueError('resolved predecessor receipt verification failed')
        evidence['resolvedRows'].append({'historyId': predecessor, 'receipts': resolved_count})
    print(json.dumps(evidence, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.TimeoutExpired) as error:
        print(f'Fixture stopped: {error}', file=sys.stderr)
        sys.exit(1)
