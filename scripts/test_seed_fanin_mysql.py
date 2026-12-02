"""Opt-in actual MySQL operator seam; owns only one generated disposable schema."""
from datetime import datetime, timedelta, timezone
import copy
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from test_seed_fanin_receipts import SCRIPT, fixture_inputs, call_baseline, stamp, rehash_publication


@unittest.skipUnless(os.environ.get('HISTORYQUAL_TEST_MYSQL_CONTAINER'), 'opt-in disposable MySQL required')
class ActualSeedTests(unittest.TestCase):
    def test_seed_rerun_and_managed_rejection(self):
        container=os.environ['HISTORYQUAL_TEST_MYSQL_CONTAINER']
        schema='osc419_seed_'+str(time.time_ns())
        def sql(statement):
            result=subprocess.run(['docker','exec','-i',container,'mysql','--batch','--raw',
                '--skip-column-names','-uroot'],input=statement,text=True,capture_output=True,timeout=120)
            self.assertEqual(result.returncode,0,result.stderr)
            return result.stdout.strip()
        sql('CREATE DATABASE '+schema+' CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;')
        try:
            with tempfile.TemporaryDirectory() as d:
                folder=Path(d); plan,m,e=fixture_inputs(folder, age_seconds=860)
                db=json.loads(sql("SELECT JSON_OBJECT('host',@@hostname,'serverId',@@server_uuid,'serverTime',DATE_FORMAT(UTC_TIMESTAMP(6),'%Y-%m-%dT%H:%i:%s.%fZ'),'uptime',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Uptime') AS UNSIGNED),'clearSchema',CAST('true' AS JSON),'counters',JSON_OBJECT());"))
                m['database']=db
                (folder/'manifest.json').write_text(json.dumps(m,separators=(',',':')))
                self.assertEqual(call_baseline(folder).returncode,0)
                sql('USE '+schema+'''; CREATE TABLE AM_AlertHistory(ID CHAR(36) PRIMARY KEY,fingerprint VARCHAR(64),alertname VARCHAR(255),status VARCHAR(16),resolved_at DATETIME(6),resolution_mode VARCHAR(32),managed_owned BOOL NOT NULL DEFAULT 0,clear_evidence_created_at DATETIME(6),clear_distinct_count BIGINT);
                CREATE TABLE AM_AlertHistoryLabel(AlertHistoryID CHAR(36),Label VARCHAR(255),Value VARCHAR(255),INDEX(AlertHistoryID));
                CREATE TABLE AM_ManagedReceiverEpisode(history_id CHAR(36),clear_history_id CHAR(36));
                CREATE TABLE AM_AlertHistoryWriteReceipt(id BIGINT PRIMARY KEY AUTO_INCREMENT,delivery_id CHAR(36) UNIQUE,request_digest CHAR(64),history_id CHAR(36),state VARCHAR(16),disposition VARCHAR(32),created_at DATETIME(6),native_binding JSON,managed_execution_id CHAR(36),INDEX(history_id));
                CREATE TABLE AM_NativeCallbackReceipt(delivery_id CHAR(36) PRIMARY KEY,source_delivery_id CHAR(36),member_index INT,batch_digest CHAR(64),manifest JSON);
                CREATE TABLE AM_NativeCallbackBatch(digest CHAR(64) PRIMARY KEY,body MEDIUMBLOB);''')
                def q(v): return "CONVERT(X'"+str(v).encode().hex()+"' USING utf8mb4) COLLATE utf8mb4_unicode_ci"
                row=m['rows'][0]
                labels=dict(alertname=row['alertName'],oscar_test_run_id=plan['runId'],oscar_test_harness='history-qualify',
                    oscar_test_event_id=row['source'],correlation_key='ct-history:fixture_test:fanin-00',resolution_mode='trap_clear')
                sql('USE '+schema+'; INSERT INTO AM_AlertHistory(ID,fingerprint,alertname,status,resolution_mode) VALUES ('+
                    ','.join(q(v) for v in (row['historyId'],row['fingerprint'],row['alertName'],'firing','trap_clear'))+');')
                for key,value in labels.items():
                    sql('USE '+schema+'; INSERT INTO AM_AlertHistoryLabel VALUES ('+','.join(q(v) for v in (row['historyId'],key,value))+');')
                for ref in row['calibration']:
                    delivery=dict(lifecycle_seq=1,episode_ref=ref['episodeRef'],delivery_id=ref['callbackId'],
                        native_variant=dict(fingerprint=ref['nativeFingerprint'],starts_at=ref['nativeStart']),state='firing')
                    binding=dict(delivery=delivery,index=0)
                    alert=dict(labels=dict(labels,severity=ref['severity'],am_fingerprint=ref['nativeFingerprint']),startsAt=ref['nativeStart'],status='firing')
                    body=dict(alerts=[alert],oscarNativeDeliveries=[binding])
                    decision=dict(m['policy'],fingerprint=row['fingerprint'],contract_version='fingerprint-decision-v1',
                        excluded_fields=['severity'],matched_revisions=[],reasons=[],issues=[],fallback_basis=None)
                    command=dict(delivery_id=ref['deliveryId'],delivery_digest=ref['requestDigest'],history=dict(
                        sourceDeliveryId=ref['callbackId'],fingerprint=row['fingerprint'],fingerprint_decision=decision))
                    batch=hashlib.sha256(ref['callbackId'].encode()).hexdigest()
                    sql('USE '+schema+'; INSERT INTO AM_NativeCallbackBatch VALUES ('+q(batch)+','+q(json.dumps(body))+'); '+
                        'INSERT INTO AM_NativeCallbackReceipt VALUES ('+','.join((q(ref['callbackId']),q(ref['deliveryId']),'0',q(batch),q(json.dumps(dict(source_history_command=command)))))+'); '+
                        'INSERT INTO AM_AlertHistoryWriteReceipt(id,delivery_id,request_digest,history_id,state,disposition,created_at,native_binding) VALUES ('+
                        ','.join((ref['receiptId'],q(ref['deliveryId']),q(ref['requestDigest']),q(row['historyId']),q('complete'),q('updated'),'UTC_TIMESTAMP(6)',q(json.dumps(binding))))+');')
                defaults=folder/'mysql.cnf'; defaults.write_text('[client]\n'); defaults.chmod(0o600)
                adapter=folder/'mysql-adapter'
                failure=folder/'fail-after-batch'
                adapter.write_text('#!'+sys.executable+'\nimport pathlib,subprocess,sys\na=[x for x in sys.argv[1:] if not x.startswith("--defaults-extra-file=")]\nsql=sys.stdin.read()\nresult=subprocess.run(["docker","exec","-i",'+repr(container)+',"mysql","-uroot"]+a,input=sql,text=True)\nif result.returncode==0 and "INSERT INTO AM_AlertHistoryWriteReceipt" in sql and pathlib.Path('+repr(str(failure))+').exists(): sys.exit(3)\nsys.exit(result.returncode)\n')
                adapter.chmod(0o700)
                argv=[sys.executable,str(SCRIPT),'apply','--manifest',str(folder/'manifest.json'),'--plan',str(folder/'plan.json'),
                    '--baseline',str(folder/'baseline.json'),'--defaults-extra-file',str(defaults),'--database',schema,
                    '--mysql',str(adapter),'--expected-db-host',db['host'],'--expected-db-server-id',db['serverId'],
                    '--confirm-isolated-target','lab','--writers-stopped']
                failure.touch()
                partial=subprocess.run(argv+['--out',str(folder/'interrupted')],text=True,capture_output=True,timeout=60)
                self.assertNotEqual(partial.returncode,0)
                self.assertFalse((folder/'interrupted').exists())
                self.assertEqual(sql('USE '+schema+'; SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt;'),'1004')
                failure.unlink()
                for name in ('seed1','seed2'):
                    result=subprocess.run(argv+['--out',str(folder/name)],text=True,capture_output=True,timeout=300)
                    self.assertEqual(result.returncode,0,result.stderr)
                    self.assertEqual(sql('USE '+schema+'; SELECT COUNT(*) FROM AM_AlertHistoryWriteReceipt;'),'55004')
                    proof=json.loads((folder/name).read_text())
                    self.assertEqual(proof['rows'][0]['fixtureReceipts'],55000)
                resume=stamp(datetime.now(timezone.utc))
                e['capturedAt']=stamp(datetime.now(timezone.utc))
                for report in e['bootstrap']['service_reports']:
                    if report['service']!='taskmanager':
                        report['observation_envelope'].update(nonce='1'*64,mac='2'*64)
                publication=e['bootstrap']['publication']
                publication['compatibility']['service_reports']=copy.deepcopy(e['bootstrap']['service_reports'])
                rehash_publication(publication)
                (folder/'environment.json').write_text(json.dumps(e))
                complete=[x for x in argv if x!='--writers-stopped']
                complete[2]='complete'
                complete+=['--seed-proof',str(folder/'seed2'),'--environment',str(folder/'environment.json'),
                    '--writers-running','--route-ready','--resume-verified-at',resume,'--out',str(folder/'complete.json')]
                result=subprocess.run(complete,text=True,capture_output=True,timeout=60)
                self.assertEqual(result.returncode,0,result.stderr)
                proof=json.loads((folder/'complete.json').read_text())
                self.assertEqual(proof['depthEvidence'],'OPERATOR_VERIFIED_DEPTH')
                self.assertEqual(proof['rows'][0]['fixtureReceipts'],55000)
                self.assertEqual(proof['rows'][0]['ordinaryReceipts'],55004)
                self.assertEqual(proof['seedProofDigest'],hashlib.sha256((folder/'seed2').read_bytes()).hexdigest())
                # Fresh environment drift must fail before any ready proof is published.
                e['runtimes'][0]['configDigest']='f'*64
                e['capturedAt']=stamp(datetime.now(timezone.utc))
                (folder/'environment.json').write_text(json.dumps(e))
                bad=complete[:-1]+[str(folder/'changed-env.json')]
                result=subprocess.run(bad,text=True,capture_output=True,timeout=60)
                self.assertNotEqual(result.returncode,0)
                self.assertFalse((folder/'changed-env.json').exists())
                e['runtimes'][0]['configDigest']='c'*64
                (folder/'environment.json').write_text(json.dumps(e))
                # A changed effective policy breaks the calibration chain before reseeding.
                sql('USE '+schema+"; UPDATE AM_NativeCallbackReceipt SET manifest=JSON_SET(manifest,'$.source_history_command.history.fingerprint_decision.serving_mode','published') WHERE member_index=0;")
                result=subprocess.run(argv+['--out',str(folder/'changed-policy')],text=True,capture_output=True,timeout=60)
                self.assertNotEqual(result.returncode,0)
                self.assertFalse((folder/'changed-policy').exists())
                sql('USE '+schema+"; UPDATE AM_NativeCallbackReceipt SET manifest=JSON_SET(manifest,'$.source_history_command.history.fingerprint_decision.serving_mode','compatibility');")
                # Losing even one synthetic receipt cannot satisfy the exact depth contract.
                sql('USE '+schema+'; DELETE FROM AM_AlertHistoryWriteReceipt WHERE native_binding IS NULL LIMIT 1;')
                result=subprocess.run(complete[:-1]+[str(folder/'partial.json')],text=True,capture_output=True,timeout=60)
                self.assertNotEqual(result.returncode,0)
                self.assertFalse((folder/'partial.json').exists())
                sql('USE '+schema+'; UPDATE AM_AlertHistory SET managed_owned=1;')
                result=subprocess.run(argv+['--out',str(folder/'managed')],text=True,capture_output=True,timeout=60)
                self.assertNotEqual(result.returncode,0)
                self.assertFalse((folder/'managed').exists())
        finally:
            sql('DROP DATABASE '+schema+';')


if __name__=='__main__': unittest.main()
