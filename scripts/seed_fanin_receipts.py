#!/usr/bin/env python3
"""Bounded operator-only OSC-419 hot-row receipt fixture; never invoked by the service."""
import argparse
import copy
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import stat
import uuid
import sys

LIMIT = 1024 * 1024


def private_bytes(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as stream:
        info = os.fstat(stream.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise ValueError('input must be an owner-only regular file')
        data = stream.read(LIMIT + 1)
        if len(data) > LIMIT:
            raise ValueError('private input exceeds 1 MiB')
        return data


def digest(data):
    return hashlib.sha256(data).hexdigest()


def compact(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError('duplicate JSON key')
        result[key] = value
    return result


def read_json(path):
    data = private_bytes(path)
    return json.loads(data, object_pairs_hook=unique_object), digest(data)


def keys(value, expected):
    if not isinstance(value, dict) or set(value) != set(expected.split()):
        raise ValueError('unexpected or missing proof fields')


def timestamp(value):
    parsed = datetime.fromisoformat(value.replace('Z', '+00:00'))
    if parsed.tzinfo is None:
        raise ValueError('UTC timestamp required')
    return parsed.astimezone(timezone.utc)


def utcnow():
    return datetime.now(timezone.utc)


def stamp(value):
    return value.isoformat(timespec='microseconds').replace('+00:00', 'Z')


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def identifier(value):
    require(isinstance(value, str) and re.fullmatch(r'[A-Za-z0-9_-]{1,64}', value), 'invalid closed-plan identity')


def hex_digest(value):
    require(isinstance(value, str) and re.fullmatch(r'[0-9a-f]{64}', value), 'invalid digest')


def validate_plan_manifest(plan, manifest, plan_hash):
    keys(plan, 'format runId target start fanInKeys repeats fixtureHoldSeconds spacingSeconds validitySeconds events')
    require(plan['format'] == 'corrtest-history-fanin-v1' and plan['fixtureHoldSeconds'] == 900,
            'aged fan-in plan required')
    identifier(plan['runId'])
    identifier(plan['target'])
    require(type(plan['fanInKeys']) is int and 1 <= plan['fanInKeys'] <= 16 and
            type(plan['repeats']) is int and 1 <= plan['repeats'] <= 32 and
            plan['spacingSeconds'] == 15 and plan['validitySeconds'] == 10, 'plan bounds changed')
    start = timestamp(plan['start'])
    require(2000 <= start.year <= 2100 and start.microsecond == 0, 'plan date outside closed bounds')
    expected = []
    for round_index in range(plan['repeats'] + 2):
        offset = round_index * 15 + (900 if round_index >= 2 else 0)
        for key in range(plan['fanInKeys']):
            for severity in (('major',) if round_index == 0 else SEVERITIES):
                expected.append(dict(id=f'fanin-{round_index:02d}-{key:02d}-{severity}',
                    case=f'fanin-{key:02d}', source='problem', mode='trap_clear', clear=False,
                    sendOffsetSeconds=offset, eventOffsetSeconds=offset, endOffsetSeconds=offset+10,
                    uptime=None, severity=severity))
    require(plan['events'] == expected, 'plan differs from closed schedule')
    keys(manifest, 'format runId target planDigest holdStart completionDeadline measuredStart database policy rows')
    require(manifest['format'] == 'corrtest-fanin-fixture-v1' and manifest['runId'] == plan['runId'] and
            manifest['target'] == plan['target'] and manifest['planDigest'] == plan_hash, 'foreign manifest')
    for field,offset in [('holdStart',30),('completionDeadline',915),('measuredStart',930)]:
        require(timestamp(manifest[field]) == start + timedelta(seconds=offset), 'fixture timing differs from closed plan')
    policy = manifest['policy']
    keys(policy, 'publication_id generation serving_mode mode used_fields')
    required_fields = {'alertname','correlation_key','oscar_test_event_id','oscar_test_harness','oscar_test_run_id','resolution_mode'}
    fields = policy['used_fields']
    require(policy['publication_id'] == 'compatibility-baseline' and policy['generation'] == 0 and
            policy['serving_mode'] == 'compatibility' and policy['mode'] == 'excluded' and
            isinstance(fields,list) and len(fields) == len(set(fields)) and
            required_fields <= set(fields) <= required_fields | {'is_resolution'}, 'unsupported effective policy')
    database = manifest['database']
    keys(database, 'host serverId serverTime uptime clearSchema counters')
    require(isinstance(database['host'],str) and database['host'] and isinstance(database['serverId'],str) and
            database['serverId'] and type(database['uptime']) is int and 5 <= database['uptime'] <= 3155760000,
            'invalid database identity')
    timestamp(database['serverTime'])
    require(isinstance(manifest['rows'],list) and len(manifest['rows']) == plan['fanInKeys'], 'incomplete pinned rows')
    ids, receipts, callbacks, deliveries = set(), set(), set(), set()
    for index,row in enumerate(manifest['rows']):
        keys(row, 'historyId fingerprint source alertName calibration')
        require(str(uuid.UUID(row['historyId'])) == row['historyId'] and row['historyId'] not in ids, 'duplicate/invalid pinned History')
        ids.add(row['historyId'])
        case = f'fanin-{index:02d}'
        require(row['source'] == plan['runId']+'-'+case+'-problem' and
                row['alertName'] == 'CORRTEST_HISTORY_'+plan['runId']+'_'+case and
                isinstance(row['fingerprint'],str) and 1 <= len(row['fingerprint']) <= 64, 'foreign History source')
        require(len(row['calibration']) == 4, 'four calibration variants required')
        native = set()
        for severity,ref in zip(SEVERITIES,row['calibration']):
            keys(ref, 'severity receiptId deliveryId callbackId requestDigest nativeFingerprint nativeStart episodeRef')
            require(ref['severity'] == severity and isinstance(ref['receiptId'],str) and re.fullmatch(r'[1-9][0-9]{0,19}',ref['receiptId']) and
                    ref['receiptId'] not in receipts and ref['deliveryId'] not in deliveries and
                    ref['callbackId'] not in callbacks and ref['nativeFingerprint'] not in native,
                    'ambiguous calibration variant')
            require(all(isinstance(ref[k],str) and 1 <= len(ref[k]) <= 128 for k in
                        ('deliveryId','callbackId','nativeFingerprint')), 'invalid native identity')
            receipts.add(ref['receiptId']); deliveries.add(ref['deliveryId']); callbacks.add(ref['callbackId'])
            native.add(ref['nativeFingerprint'])
            hex_digest(ref['requestDigest'])
            require(timestamp(ref['nativeStart']) == start+timedelta(seconds=15), 'foreign calibration start')
            keys(ref['episodeRef'], 'authority_id episode_id generation variant_revision')
            require(all(isinstance(ref['episodeRef'][k],str) and ref['episodeRef'][k] for k in ('authority_id','episode_id')) and
                    all(type(ref['episodeRef'][k]) is int and ref['episodeRef'][k]>0 for k in ('generation','variant_revision')), 'invalid native episode')
    return start


SEVERITIES = ('major','minor','warning','critical')
SERVICES = {'alertmanager','webhookreceiver','correlator','taskmanager','native-alertmanager'}


def environment_value(capture, manifest, now):
    keys(capture, 'target capturedAt bootstrap runtimes')
    at = timestamp(capture['capturedAt'])
    require(capture['target'] == manifest['target'] and timestamp(manifest['holdStart']) <= at and
            -2 <= (now-at).total_seconds() <= 30, 'foreign or stale environment capture')
    bootstrap = capture['bootstrap']
    require(bootstrap.get('blocking_issues') == [] and bootstrap.get('environment_drift') is False,
            'bootstrap blockers or environment drift')
    publication = bootstrap['publication']
    require(publication['publication_id'] == 'compatibility-baseline' and publication['generation'] == 0,
            'unsupported bootstrap publication')
    hex_digest(publication['digest'])
    require(publication['digest'] == digest(compact({k:v for k,v in publication.items() if k!='digest'})),
            'publication digest differs from original payload')
    reports = bootstrap['service_reports']
    require(len(reports) == 3 and {r['service'] for r in reports} == {'alertmanager','correlator','taskmanager'},
            'missing or duplicate bootstrap service report')
    require(publication.get('compatibility',{}).get('service_reports') == reports,
            'publication service inventory differs from bootstrap reports')
    fields = ('service','effective_entries','generic_patterns','snmp_patterns','skipped_generic_patterns',
              'skipped_snmp_patterns','legacy_exclusions','build_id','build_provenance','producer_contract')
    selected = []
    for report in reports:
        require(report['service'] == 'taskmanager' or isinstance(report.get('observation_envelope'),dict),
                'missing actual service observation envelope')
        if report['service'] != 'taskmanager':
            envelope=report['observation_envelope']
            keys(envelope,'version purpose service nonce report mac')
            require(envelope['version']==1 and envelope['purpose']=='oscar-fingerprint-effective-baseline-v1' and
                    envelope['service']==report['service'], 'invalid baseline observation envelope')
            hex_digest(envelope['nonce']); hex_digest(envelope['mac'])
            require(envelope['report']=={k:v for k,v in report.items() if k!='observation_envelope'},
                    'observation report differs from published service inventory')
            # MAC authentication belongs to the authenticated endpoint, not an operator copy with no service key.
        selected.append({field:report[field] for field in fields})
    runtimes = capture['runtimes']
    require(len(runtimes) == len(SERVICES) and {r['service'] for r in runtimes} == SERVICES,
            'missing or duplicate runtime service')
    for runtime in runtimes:
        keys(runtime, 'service imageId configDigest policyMode')
        require(re.fullmatch(r'sha256:[0-9a-f]{64}',runtime['imageId']), 'immutable running image required')
        hex_digest(runtime['configDigest'])
        expected = 'not-applicable' if runtime['service']=='native-alertmanager' else 'compatibility'
        require(runtime['policyMode'] == expected, 'effective compatibility mode required')
    # Preserve every semantic field, including unknown fields. Only these exact
    # transport-attestation fields vary between authenticated observations.
    stable_publication = copy.deepcopy(publication)
    del stable_publication['digest']
    for report in stable_publication['compatibility']['service_reports']:
        if report['service'] != 'taskmanager':
            del report['observation_envelope']['nonce']
            del report['observation_envelope']['mac']
    return dict(publication=stable_publication,
                serviceReports=sorted(selected,key=lambda r:r['service']), runtimes=sorted(runtimes,key=lambda r:r['service']))


def write_proof(path, proof):
    # Publish only complete fsynced bytes, without ever replacing prior evidence.
    temporary = path.parent / ('.'+path.name+'.'+uuid.uuid4().hex+'.tmp')
    published = False
    try:
        fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd,'wb') as stream:
            stream.write(compact(proof))
            stream.flush()
            os.fsync(stream.fileno())
        os.link(temporary,path,follow_symlinks=False)
        published = True
        directory = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    except BaseException:
        if published:
            path.unlink()
        raise
    finally:
        temporary.unlink(missing_ok=True)


def quote(value):
    return "CONVERT(X'" + str(value).encode().hex() + "' USING utf8mb4) COLLATE utf8mb4_unicode_ci"


class Database:
    def __init__(self, args, manifest):
        require(args.defaults_extra_file is not None, 'private mysql defaults required')
        private_bytes(args.defaults_extra_file)
        require(re.fullmatch(r'[A-Za-z0-9_]{1,64}', args.database), 'invalid database name')
        require(args.confirm_isolated_target == manifest['target'] and
                args.expected_db_host == manifest['database']['host'] and
                args.expected_db_server_id == manifest['database']['serverId'], 'explicit isolated database identity required')
        self.args, self.manifest = args, manifest

    def query(self, sql, write=False):
        remaining = (timestamp(self.manifest['completionDeadline'])-utcnow()).total_seconds()
        require(remaining > 1, 'fixture deadline elapsed')
        prefix = "SET SESSION time_zone='+00:00'; SET SESSION innodb_lock_wait_timeout=5; "
        if not write:
            prefix += 'START TRANSACTION READ ONLY; '
            sql += '\nROLLBACK;'
        # Fixed argument vector and SQL stdin. Credentials are never echoed.
        result = subprocess.run([self.args.mysql, '--defaults-extra-file='+str(self.args.defaults_extra_file),
            '--batch','--raw','--skip-column-names','--database='+self.args.database],
            input=prefix+sql,text=True,capture_output=True,timeout=min(120,remaining))
        require(result.returncode == 0, 'mysql operation failed; inspect target privately; partial fixture is rerunnable')
        require(len(result.stdout.encode()) <= LIMIT, 'mysql proof exceeds output bound')
        return result.stdout.strip()

    def identity(self):
        result = json.loads(self.query("SELECT JSON_OBJECT('host',@@hostname,'serverId',@@server_uuid,'serverTime',DATE_FORMAT(UTC_TIMESTAMP(6),'%Y-%m-%dT%H:%i:%s.%fZ'),'uptime',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Uptime') AS UNSIGNED),'clearSchema',IF((SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='AM_AlertHistory' AND column_name IN ('clear_evidence_created_at','clear_distinct_count'))=2,CAST('true' AS JSON),CAST('false' AS JSON)),'counters',JSON_OBJECT());"))
        baseline = self.manifest['database']
        require(result['host'] == baseline['host'] and result['serverId'] == baseline['serverId'] and
                type(result['uptime']) is int and 5 <= result['uptime'] <= 3155760000 and
                result['uptime'] >= baseline['uptime'], 'database identity or uptime changed')
        old_boot = timestamp(baseline['serverTime'])-timedelta(seconds=baseline['uptime'])
        new_boot = timestamp(result['serverTime'])-timedelta(seconds=result['uptime'])
        require(abs((old_boot-new_boot).total_seconds()) <= 2, 'database reboot detected')
        return result

    def verify_rows(self, plan):
        self.identity()
        for index,row in enumerate(self.manifest['rows']):
            labels = {'oscar_test_run_id':plan['runId'],'oscar_test_harness':'history-qualify',
                      'oscar_test_event_id':row['source'],'correlation_key':f"ct-history:{plan['runId']}:fanin-{index:02d}",
                      'resolution_mode':'trap_clear'}
            predicates = ''.join(f" AND (SELECT COUNT(*) FROM AM_AlertHistoryLabel l WHERE l.AlertHistoryID=h.ID AND l.Label={quote(k)} AND l.Value={quote(v)})=1" for k,v in labels.items())
            sql = f"""SELECT COUNT(*) FROM AM_AlertHistory h WHERE h.ID={quote(row['historyId'])}
 AND h.fingerprint={quote(row['fingerprint'])} AND h.alertname={quote(row['alertName'])}
 AND h.status='firing' AND h.resolved_at IS NULL AND h.resolution_mode='trap_clear' AND h.managed_owned=0
 AND NOT EXISTS (SELECT 1 FROM AM_ManagedReceiverEpisode e WHERE e.history_id=h.ID OR e.clear_history_id=h.ID)
 AND NOT EXISTS (SELECT 1 FROM AM_AlertHistoryWriteReceipt r WHERE r.history_id=h.ID AND r.managed_execution_id IS NOT NULL){predicates};"""
            require(self.query(sql) == '1', 'pinned row missing, changed, resolved or managed')
            for ref in row['calibration']:
                raw = self.query(f"""SELECT JSON_OBJECT('deliveryId',r.delivery_id,'requestDigest',r.request_digest,
 'historyId',r.history_id,'state',r.state,'binding',r.native_binding,'callbackId',c.delivery_id,
 'sourceDeliveryId',c.source_delivery_id,'index',c.member_index,'command',JSON_EXTRACT(c.manifest,'$.source_history_command'),
 'member',JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.oscarNativeDeliveries[',c.member_index,']')),
 'alert',JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.alerts[',c.member_index,']')))
 FROM AM_AlertHistoryWriteReceipt r JOIN AM_NativeCallbackReceipt c ON c.delivery_id={quote(ref['callbackId'])}
 JOIN AM_NativeCallbackBatch b ON b.digest=c.batch_digest WHERE r.id={int(ref['receiptId'])};""")
                require(raw and '\n' not in raw, 'calibration linkage missing or ambiguous')
                proof = json.loads(raw)
                require(proof['state']=='complete' and proof['historyId']==row['historyId'] and
                        proof['deliveryId']==proof['sourceDeliveryId']==ref['deliveryId'] and
                        proof['callbackId']==ref['callbackId'] and proof['requestDigest']==ref['requestDigest'],
                        'calibration receipt identity changed')
                binding,member = proof['binding'],proof['member']
                require(isinstance(binding,dict) and isinstance(member,dict) and type(proof['index']) is int and
                        binding.get('index')==member.get('index')==proof['index'], 'native member index changed')
                for delivery in (binding['delivery'],member['delivery']):
                    require(delivery['delivery_id']==ref['callbackId'] and delivery['episode_ref']==ref['episodeRef'] and
                            delivery['native_variant']['fingerprint']==ref['nativeFingerprint'] and
                            timestamp(delivery['native_variant']['starts_at'])==timestamp(ref['nativeStart']) and
                            delivery['state']=='firing' and type(delivery.get('lifecycle_seq')) is int and delivery['lifecycle_seq']>0,
                            'native calibration identity changed')
                require(binding['delivery']['lifecycle_seq']==member['delivery']['lifecycle_seq'], 'native sequence changed')
                alert=proof['alert']
                expected=dict(labels,alertname=row['alertName'],severity=ref['severity'])
                require(all(alert['labels'].get(k)==v for k,v in expected.items()) and alert['status']=='firing' and timestamp(alert['startsAt'])==timestamp(ref['nativeStart']),
                        'calibration source labels changed')
                command=proof['command']; history=command['history']
                require(command['delivery_id']==ref['deliveryId'] and command['delivery_digest']==ref['requestDigest'] and
                        history['sourceDeliveryId']==ref['callbackId'] and history['fingerprint']==row['fingerprint'] and
                        {k:history['fingerprint_decision'].get(k) for k in (*self.manifest['policy'],'fingerprint')}==dict(self.manifest['policy'],fingerprint=row['fingerprint']),
                        'calibration source command or effective policy changed')

    def depth(self, row):
        namespace=f"corrtest/OSC-419/fanin/{self.manifest['planDigest']}/{row['historyId']}"
        marker=digest(namespace.encode())
        count=json.loads(self.query(f"""SELECT JSON_OBJECT('ordinaryReceipts',COUNT(*),'fixtureReceipts',COALESCE(SUM(request_digest={quote(marker)}),0),
 'validFixture',COALESCE(SUM(request_digest={quote(marker)} AND state='complete' AND disposition='updated' AND native_binding IS NULL),0),
 'oldestFixtureAt',DATE_FORMAT(MIN(IF(request_digest={quote(marker)},created_at,NULL)),'%Y-%m-%dT%H:%i:%s.%fZ'),
 'newestFixtureAt',DATE_FORMAT(MAX(IF(request_digest={quote(marker)},created_at,NULL)),'%Y-%m-%dT%H:%i:%s.%fZ'))
 FROM AM_AlertHistoryWriteReceipt WHERE history_id={quote(row['historyId'])} AND managed_execution_id IS NULL;"""))
        count.update(historyId=row['historyId'],fingerprint=row['fingerprint'],source=row['source'],fixtureDigest=marker)
        return count

    def seed(self, row):
        namespace=f"corrtest/OSC-419/fanin/{self.manifest['planDigest']}/{row['historyId']}"
        marker=digest(namespace.encode())
        # All batches are deterministic, including timestamp; interrupted/rerun fixtures converge exactly.
        old=stamp(timestamp(self.manifest['holdStart'])-timedelta(seconds=30,days=1))
        old_sql=quote(old.replace('T',' ').replace('Z',''))
        for start in range(0,55000,1000):
            values=','.join('('+','.join((quote(str(uuid.uuid5(uuid.NAMESPACE_URL,namespace+'/'+str(i)))),
                quote(marker),quote(row['historyId']),"'complete'","'updated'",old_sql))+')' for i in range(start,start+1000))
            self.query('INSERT INTO AM_AlertHistoryWriteReceipt (delivery_id,request_digest,history_id,state,disposition,created_at) VALUES '+values+' ON DUPLICATE KEY UPDATE delivery_id=delivery_id;',write=True)


def checked_depth(db, plan):
    rows=[]
    for row in db.manifest['rows']:
        value=db.depth(row)
        require(value.pop('validFixture')==55000 and value['fixtureReceipts']==55000 and value['ordinaryReceipts']>=55004,
                'fixture depth incomplete or invalid')
        oldest,newest=timestamp(value['oldestFixtureAt']),timestamp(value['newestFixtureAt'])
        require(oldest<=newest<timestamp(plan['start'])-timedelta(minutes=1), 'synthetic receipts enter collection window')
        rows.append(value)
    return rows


def checked_baseline(path, manifest_hash, plan_hash):
    baseline,baseline_hash=read_json(path)
    keys(baseline,'format planDigest manifestDigest environmentDigest environment captureDigest capturedAt')
    require(baseline['format']=='corrtest-fanin-environment-baseline-v1' and baseline['planDigest']==plan_hash and
            baseline['manifestDigest']==manifest_hash and baseline['environmentDigest']==digest(compact(baseline['environment'])),
            'foreign or invalid environment baseline')
    return baseline,baseline_hash


def database_stage(args, plan, manifest, plan_hash, manifest_hash):
    require(args.baseline is not None, 'bound environment baseline required')
    baseline,baseline_hash=checked_baseline(args.baseline,manifest_hash,plan_hash)
    db=Database(args,manifest)
    if args.command=='apply':
        require(db.query("SELECT COUNT(*) FROM information_schema.events WHERE event_schema=DATABASE() AND status='ENABLED';")=='0',
                'enabled database events violate writer fence')
        db.verify_rows(plan)
        for row in manifest['rows']:
            db.seed(row)
        db.verify_rows(plan)
        rows=checked_depth(db,plan)
        write_proof(args.out,dict(format='corrtest-fanin-seed-proof-v1',planDigest=plan_hash,manifestDigest=manifest_hash,
            environmentBaselineDigest=baseline_hash,environmentDigest=baseline['environmentDigest'],
            database=db.identity(),rows=rows,seededAt=stamp(utcnow())))
        return
    require(args.writers_running and args.route_ready and args.resume_verified_at,
            'post-resume writer and route readiness required')
    require(not args.writers_stopped, 'stopped-writer completion forbidden')
    require(args.seed_proof is not None and args.environment is not None, 'seed proof and fresh environment required')
    seed,seed_hash=read_json(args.seed_proof)
    keys(seed,'format planDigest manifestDigest environmentBaselineDigest environmentDigest database rows seededAt')
    require(seed['format']=='corrtest-fanin-seed-proof-v1' and seed['planDigest']==plan_hash and
            seed['manifestDigest']==manifest_hash and seed['environmentBaselineDigest']==baseline_hash and
            seed['environmentDigest']==baseline['environmentDigest'], 'foreign seed or environment proof')
    resume=timestamp(args.resume_verified_at)
    require(timestamp(manifest['holdStart'])<=timestamp(baseline['capturedAt'])<=timestamp(seed['seededAt'])<=resume<=utcnow(),
            'invalid baseline seed resume sequence')
    capture,capture_hash=read_json(args.environment)
    environment=environment_value(capture,manifest,utcnow())
    require(timestamp(capture['capturedAt'])>=resume and digest(compact(environment))==baseline['environmentDigest'],
            'environment changed or captured before resume')
    started=utcnow()
    deadline=timestamp(manifest['completionDeadline'])
    require(started>=deadline-timedelta(seconds=60), 'completion query is too early for fixed hold')
    db.verify_rows(plan)
    rows=checked_depth(db,plan)
    database=db.identity()
    completed=utcnow()
    duration=(completed-started).total_seconds()
    require(0<=duration<=120 and completed<=deadline and
            started-timedelta(seconds=2)<=timestamp(database['serverTime'])<=completed+timedelta(seconds=2),
            'completion query stale, late or clock inconsistent')
    require(seed['database']['host']==database['host'] and seed['database']['serverId']==database['serverId'] and
            [{k:v for k,v in r.items() if k!='ordinaryReceipts'} for r in seed['rows']]==
            [{k:v for k,v in r.items() if k!='ordinaryReceipts'} for r in rows], 'seed row proof changed after restart')
    # Ordinary writers may legitimately add receipts after resume; exact synthetic fixture remains unchanged.
    proof=dict(format='corrtest-fanin-fixture-completion-v1',runId=manifest['runId'],target=manifest['target'],
        planDigest=plan_hash,manifestDigest=manifest_hash,measuredStart=manifest['measuredStart'],database=database,
        resumeVerifiedAt=stamp(resume),queryStartedAt=stamp(started),queryCompletedAt=stamp(completed),
        capturedAt=stamp(utcnow()),queryMillis=round(duration*1000),writersRunning=True,routeReady=True,
        environmentDigest=baseline['environmentDigest'],environmentBaselineDigest=baseline_hash,seedProofDigest=seed_hash,
        depthEvidence='OPERATOR_VERIFIED_DEPTH',rows=rows)
    write_proof(args.out,proof)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('command', choices=('baseline', 'apply', 'complete'))
    for name in ('manifest', 'plan', 'out'):
        parser.add_argument('--' + name, required=True, type=Path)
    parser.add_argument('--environment', type=Path)
    for name in ('baseline','seed-proof','defaults-extra-file'):
        parser.add_argument('--'+name,type=Path)
    for name in ('expected-db-host','expected-db-server-id','confirm-isolated-target','resume-verified-at'):
        parser.add_argument('--'+name)
    parser.add_argument('--database',default='oscar')
    parser.add_argument('--mysql',default='mysql')
    for name in ('writers-stopped','writers-running','route-ready'):
        parser.add_argument('--'+name,action='store_true')
    args = parser.parse_args()
    manifest, manifest_hash = read_json(args.manifest)
    plan, plan_hash = read_json(args.plan)
    validate_plan_manifest(plan, manifest, plan_hash)
    require(utcnow() < timestamp(manifest['completionDeadline']), 'fixture deadline elapsed')
    if args.command == 'baseline':
        require(args.environment is not None, 'environment capture required')
        capture, capture_hash = read_json(args.environment)
        environment = environment_value(capture, manifest, utcnow())
        write_proof(args.out, dict(format='corrtest-fanin-environment-baseline-v1',
            planDigest=plan_hash, manifestDigest=manifest_hash, environmentDigest=digest(compact(environment)),
            environment=environment, captureDigest=capture_hash, capturedAt=capture['capturedAt']))
    else:
        if args.command == 'apply':
            require(args.writers_stopped, 'explicit stopped-writer fence required')
        database_stage(args, plan, manifest, plan_hash, manifest_hash)


if __name__ == '__main__':
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.TimeoutExpired) as error:
        print('Fixture stopped: ' + str(error), file=sys.stderr)
        sys.exit(1)
