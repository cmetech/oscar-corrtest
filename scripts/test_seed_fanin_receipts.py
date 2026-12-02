"""Operator CLI contract tests; no service or production database access."""
import copy
import hashlib
import importlib.util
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


def rehash_publication(publication):
    publication['digest'] = hashlib.sha256(json.dumps(
        {k:v for k,v in publication.items() if k!='digest'},
        sort_keys=True,separators=(',',':'),allow_nan=False).encode()).hexdigest()


def helper_module():
    spec=importlib.util.spec_from_file_location('seed_fanin_receipts', SCRIPT)
    module=importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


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
    bootstrap['publication'].update(schema_version=1, compiler_version='fingerprint-policy-v1',
        globals=[], policies=[], compatibility=dict(baseline_origin='service-reported-bootstrap',
        service_reports=copy.deepcopy(bootstrap['service_reports'])))
    rehash_publication(bootstrap['publication'])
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


class RestartEnvironmentTests(unittest.TestCase):
    def test_ac_restart_attestation_changes_preserve_full_semantic_environment(self):
        with tempfile.TemporaryDirectory() as d:
            _,manifest,before=fixture_inputs(Path(d))
            after=copy.deepcopy(before)
            after['capturedAt']=stamp(datetime.now(timezone.utc))
            for report in after['bootstrap']['service_reports']:
                if report['service']!='taskmanager':
                    report['observation_envelope'].update(nonce='1'*64,mac='2'*64)
            publication=after['bootstrap']['publication']
            publication['compatibility']['service_reports']=copy.deepcopy(after['bootstrap']['service_reports'])
            rehash_publication(publication)
            saved=copy.deepcopy((before,after))
            helper=helper_module();now=datetime.now(timezone.utc)
            self.assertEqual(helper.environment_value(before,manifest,now),helper.environment_value(after,manifest,now))
            self.assertEqual((before,after),saved)


    def test_ac_semantic_publication_drift_is_never_normalized(self):
        mutations=[lambda p:p.update(schema_version=2),lambda p:p.update(compiler_version='changed'),
            lambda p:p.update(globals=[dict(name='changed')]),lambda p:p.update(policies=[dict(mode='changed')]),
            lambda p:p['compatibility'].update(requires_acknowledged_preview=False),
            lambda p:p.update(unknown_semantic=dict(nonce='changed',mac='changed'))]
        for mutate in mutations:
            with self.subTest(mutate=mutate),tempfile.TemporaryDirectory() as d:
                _,manifest,before=fixture_inputs(Path(d));after=copy.deepcopy(before)
                mutate(after['bootstrap']['publication']);rehash_publication(after['bootstrap']['publication'])
                helper=helper_module();now=datetime.now(timezone.utc)
                self.assertNotEqual(helper.environment_value(before,manifest,now),helper.environment_value(after,manifest,now))

    def test_ac_full_report_semantics_and_runtime_drift_remain_bound(self):
        for field in ('comparisons','build_provenance','effective_entries','unknown_semantic'):
            with self.subTest(field=field),tempfile.TemporaryDirectory() as d:
                _,manifest,before=fixture_inputs(Path(d));after=copy.deepcopy(before)
                report=after['bootstrap']['service_reports'][0];report[field]={'nonce':'semantic','mac':'semantic'}
                report['observation_envelope']['report'][field]=copy.deepcopy(report[field])
                publication=after['bootstrap']['publication']
                publication['compatibility']['service_reports']=copy.deepcopy(after['bootstrap']['service_reports'])
                rehash_publication(publication)
                helper=helper_module();now=datetime.now(timezone.utc)
                self.assertNotEqual(helper.environment_value(before,manifest,now),helper.environment_value(after,manifest,now))
        for field,value in [('imageId','sha256:'+'f'*64),('configDigest','f'*64)]:
            with self.subTest(field=field),tempfile.TemporaryDirectory() as d:
                _,manifest,before=fixture_inputs(Path(d));after=copy.deepcopy(before)
                after['runtimes'][0][field]=value
                helper=helper_module();now=datetime.now(timezone.utc)
                self.assertNotEqual(helper.environment_value(before,manifest,now),helper.environment_value(after,manifest,now))

    def test_ac_invalid_attestation_bindings_fail_closed(self):
        def mutate(capture,case):
            bootstrap=capture['bootstrap'];publication=bootstrap['publication'];report=bootstrap['service_reports'][0]
            if case=='digest': publication['digest']='0'*64;return
            if case=='duplicate': publication['compatibility']['service_reports'][0]['build_id']='different'
            elif case=='signed-extra': report['observation_envelope']['report']['unknown_semantic']=True
            elif case=='outer-extra': report['unknown_semantic']=True
            elif case=='missing-envelope': report.pop('observation_envelope')
            elif case=='nonce': report['observation_envelope']['nonce']='bad'
            elif case=='mac': report['observation_envelope']['mac']='bad'
            elif case=='purpose': report['observation_envelope']['purpose']='wrong'
            elif case=='service': report['observation_envelope']['service']='wrong'
            elif case=='publication-id': publication['publication_id']='other'
            elif case=='generation': publication['generation']=1
            elif case=='duplicate-report': bootstrap['service_reports'][1]=copy.deepcopy(report)
            if case!='duplicate': publication['compatibility']['service_reports']=copy.deepcopy(bootstrap['service_reports'])
            rehash_publication(publication)
        for case in ('digest','duplicate','signed-extra','outer-extra','missing-envelope','nonce','mac','purpose','service','publication-id','generation','duplicate-report'):
            with self.subTest(case=case),tempfile.TemporaryDirectory() as d:
                _,manifest,capture=fixture_inputs(Path(d));mutate(capture,case)
                with self.assertRaises((ValueError,KeyError)):
                    helper_module().environment_value(capture,manifest,datetime.now(timezone.utc))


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
