"""Operator CLI contract tests; no service or production database access."""
import hashlib
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('seed_fanin_receipts.py')


def stamp(value):
    return value.isoformat().replace('+00:00', 'Z')


def fixture_inputs(folder, age_seconds=35):
    now = datetime.now(timezone.utc)
    start = (now - timedelta(seconds=age_seconds)).replace(microsecond=0)
    plan = dict(format='corrtest-history-fanin-v1', runId='fixture_test', target='lab',
                start=stamp(start), fanInKeys=1, repeats=1, fixtureHoldSeconds=900,
                spacingSeconds=15, validitySeconds=10, events=[])
    for round_index, offset in enumerate((0, 15, 930)):
        for severity in (('major',) if round_index == 0 else ('major', 'minor', 'warning', 'critical')):
            plan['events'].append(dict(id=f'fanin-{round_index:02d}-00-{severity}',
                case='fanin-00', source='problem', mode='trap_clear', clear=False,
                sendOffsetSeconds=offset, eventOffsetSeconds=offset, endOffsetSeconds=offset+10,
                uptime=None, severity=severity))
    data = json.dumps(plan, separators=(',', ':')).encode()
    database = dict(host='db', serverId='server', serverTime=stamp(now), uptime=10000,
                    clearSchema=True, counters={})
    policy = dict(publication_id='compatibility-baseline', generation=0,
                  serving_mode='compatibility', mode='excluded', used_fields=[
                      'alertname', 'correlation_key', 'oscar_test_event_id',
                      'oscar_test_harness', 'oscar_test_run_id', 'resolution_mode'])
    manifest = dict(format='corrtest-fanin-fixture-v1', runId=plan['runId'], target='lab',
        planDigest=hashlib.sha256(data).hexdigest(), holdStart=stamp(start+timedelta(seconds=30)),
        completionDeadline=stamp(start+timedelta(seconds=915)), measuredStart=stamp(start+timedelta(seconds=930)),
        database=database, policy=policy, rows=[dict(historyId='11111111-1111-4111-8111-111111111111',
            fingerprint='history-fp', source='fixture_test-fanin-00-problem',
            alertName='CORRTEST_HISTORY_fixture_test_fanin-00', calibration=[dict(
                severity=severity, receiptId=str(i+1), deliveryId=f'delivery-{i}', callbackId=f'callback-{i}',
                requestDigest='a'*64, nativeFingerprint=f'native-{i}', nativeStart=stamp(start+timedelta(seconds=15)),
                episodeRef=dict(authority_id='authority', episode_id=f'episode-{i}', generation=1, variant_revision=1))
                for i,severity in enumerate(('major','minor','warning','critical'))])])
    bootstrap = dict(publication=dict(publication_id='compatibility-baseline', generation=0,digest='a'*64),
                     blocking_issues=[], environment_drift=False, service_reports=[])
    for service in ('alertmanager','correlator','taskmanager'):
        bootstrap['service_reports'].append(dict(service=service, effective_entries=[], generic_patterns=[],
            snmp_patterns=[], skipped_generic_patterns=[], skipped_snmp_patterns=[], legacy_exclusions=[],
            build_id='build', build_provenance={}, producer_contract={},
            observation_envelope=None if service=='taskmanager' else dict(observed_at=stamp(now))))
    for report in bootstrap['service_reports']:
        if report['service']!='taskmanager':
            report['observation_envelope']=dict(version=1,purpose='oscar-fingerprint-effective-baseline-v1',
                service=report['service'],nonce='d'*64,mac='e'*64,report={k:v for k,v in report.items() if k!='observation_envelope'})
    environment = dict(target='lab', capturedAt=stamp(now), bootstrap=bootstrap, runtimes=[dict(
        service=service, imageId='sha256:'+'b'*64, configDigest='c'*64,
        policyMode='not-applicable' if service=='native-alertmanager' else 'compatibility')
        for service in ('alertmanager','webhookreceiver','correlator','taskmanager','native-alertmanager')])
    for name,obj in [('plan',plan),('manifest',manifest),('environment',environment)]:
        path=folder/(name+'.json')
        path.write_bytes(data if name=='plan' else json.dumps(obj,separators=(',',':')).encode())
        path.chmod(0o600)
    return plan,manifest,environment


def call_baseline(folder):
    return subprocess.run([sys.executable,str(SCRIPT),'baseline','--plan',str(folder/'plan.json'),
        '--manifest',str(folder/'manifest.json'),'--environment',str(folder/'environment.json'),
        '--out',str(folder/'baseline.json')],capture_output=True,text=True)


class BaselineTests(unittest.TestCase):
    def test_baseline_is_private_bound_and_cannot_be_overwritten(self):
        with tempfile.TemporaryDirectory() as d:
            folder=Path(d)
            plan,manifest,environment=fixture_inputs(folder)
            result=call_baseline(folder)
            self.assertEqual(result.returncode,0,result.stderr)
            proof=json.loads((folder/'baseline.json').read_text())
            self.assertEqual(proof['planDigest'],manifest['planDigest'])
            self.assertEqual(proof['manifestDigest'],hashlib.sha256((folder/'manifest.json').read_bytes()).hexdigest())
            self.assertEqual((folder/'baseline.json').stat().st_mode & 0o777,0o600)
            self.assertNotEqual(call_baseline(folder).returncode,0)


class AdversarialBaselineTests(unittest.TestCase):
    def test_empty_observation_envelope_is_not_fresh_service_evidence(self):
        with tempfile.TemporaryDirectory() as d:
            folder=Path(d);_,_,environment=fixture_inputs(folder)
            environment['bootstrap']['service_reports'][0]['observation_envelope']={}
            (folder/'environment.json').write_text(json.dumps(environment))
            self.assertNotEqual(call_baseline(folder).returncode,0)
            self.assertFalse((folder/'baseline.json').exists())

    def test_foreign_or_malformed_inputs_never_publish(self):
        mutations=[('manifest',lambda x:x.update(planDigest='b'*64)),
                   ('manifest',lambda x:x['rows'][0].update(source='foreign')),
                   ('manifest',lambda x:x['rows'][0]['calibration'][1].update(nativeFingerprint='native-0')),
                   ('manifest',lambda x:x['policy']['used_fields'].append('severity')),
                   ('environment',lambda x:x['runtimes'][0].update(policyMode='published')),
                   ('environment',lambda x:x['bootstrap'].update(environment_drift=True)),
                   ('environment',lambda x:x['runtimes'].pop()),
                   ('environment',lambda x:x.update(capturedAt='2000-01-01T00:00:00Z'))]
        for name,mutate in mutations:
            with self.subTest(name=name),tempfile.TemporaryDirectory() as d:
                folder=Path(d);fixture_inputs(folder)
                path=folder/(name+'.json');value=json.loads(path.read_text());mutate(value);path.write_text(json.dumps(value))
                self.assertNotEqual(call_baseline(folder).returncode,0)
                self.assertFalse((folder/'baseline.json').exists())


class DurableOutputTests(unittest.TestCase):
    def test_failed_fsync_never_publishes_a_ready_proof(self):
        with tempfile.TemporaryDirectory() as d:
            folder=Path(d);fixture_inputs(folder)
            wrapper=folder/'fault.py'
            wrapper.write_text("import os,runpy,sys\ndef fail(fd): raise OSError('injected fsync failure')\nos.fsync=fail\nsys.argv=sys.argv[1:]\nrunpy.run_path(sys.argv[0],run_name='__main__')\n")
            result=subprocess.run([sys.executable,str(wrapper),str(SCRIPT),'baseline',
                '--manifest',str(folder/'manifest.json'),'--plan',str(folder/'plan.json'),
                '--environment',str(folder/'environment.json'),'--out',str(folder/'baseline.json')],
                text=True,capture_output=True)
            self.assertNotEqual(result.returncode,0)
            self.assertFalse((folder/'baseline.json').exists(), 'partially durable proof must not be visible')


class ApplyAdmissionTests(unittest.TestCase):
    def test_apply_requires_writer_fence_before_mysql(self):
        with tempfile.TemporaryDirectory() as d:
            folder=Path(d); fixture_inputs(folder)
            self.assertEqual(call_baseline(folder).returncode,0)
            result=subprocess.run([sys.executable,str(SCRIPT),'apply',
                '--manifest',str(folder/'manifest.json'),'--plan',str(folder/'plan.json'),
                '--baseline',str(folder/'baseline.json'),'--out',str(folder/'seed.json'),
                '--defaults-extra-file',str(folder/'missing-secret'), '--expected-db-host','db',
                '--expected-db-server-id','server','--confirm-isolated-target','lab'],
                capture_output=True,text=True)
            self.assertNotEqual(result.returncode,0)
            self.assertIn('explicit stopped-writer fence required',result.stderr)
            self.assertFalse((folder/'seed.json').exists())


class PrivateInputTests(unittest.TestCase):
    def test_public_manifest_is_rejected_before_database_access(self):
        with tempfile.TemporaryDirectory() as d:
            manifest = Path(d) / 'manifest.json'
            manifest.write_text('{}')
            manifest.chmod(0o644)
            result = subprocess.run([sys.executable, str(SCRIPT), 'baseline',
                                     '--manifest', str(manifest), '--plan', str(manifest),
                                     '--environment', str(manifest), '--out', str(Path(d)/'proof')],
                                    capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('owner-only regular file', result.stderr)
            self.assertFalse((Path(d)/'proof').exists())


if __name__ == '__main__':
    unittest.main()
