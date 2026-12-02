import importlib.util
import pathlib
import os
import subprocess
import unittest

spec = importlib.util.spec_from_file_location('fixture', pathlib.Path(__file__).parents[1] / 'hot_receipt_fixture.py')
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)

class FixtureTests(unittest.TestCase):
    def manifest(self):
        return {'runId': 'crt_test', 'targetHost': 'lab.example', 'rows': [{'historyId': '11111111-1111-4111-8111-111111111111', 'fingerprint': 'aabbcc', 'token': 'ct-crt_test-0', 'alertName': 'alarm', 'alertKey': 'device:ct-crt_test-0'}]}

    def test_foreign_or_malformed_manifest_refused(self):
        for field, value in [('runId', "bad';DROP"), ('targetHost', '-option')]:
            m = self.manifest(); m[field] = value
            with self.assertRaises(ValueError): fixture.validate_manifest(m)
        m = self.manifest(); m['rows'][0]['token'] = 'ct-other-0'
        with self.assertRaises(ValueError): fixture.validate_manifest(m)
        m = self.manifest(); m['rows'] *= 2
        with self.assertRaises(ValueError): fixture.validate_manifest(m)

    def test_fixture_ids_are_rerunnable_and_disjoint(self):
        a = fixture.receipt_id('crt_a', 'row', 1)
        self.assertEqual(a, fixture.receipt_id('crt_a', 'row', 1))
        self.assertNotEqual(a, fixture.receipt_id('crt_b', 'row', 1))
        self.assertNotEqual(a, fixture.receipt_id('crt_a', 'background', 1))

    def test_owned_row_check_refuses_missing_or_managed(self):
        m = self.manifest()
        for answer in ['', '0', '2']:
            with self.assertRaises(ValueError): fixture.verify_rows(lambda sql: answer, m)
        statements = []
        fixture.verify_rows(lambda sql: statements.append(sql) or ('0' if 'INFORMATION_SCHEMA' in sql else '1'), m)
        self.assertIn('AM_ManagedReceiverEpisode', statements[0])
        self.assertIn('managed_execution_id IS NOT NULL', statements[0])
        self.assertIn("h.status='firing'", statements[0])

    def test_seed_batches_are_bounded_and_do_not_delete_or_alter(self):
        calls=[]
        fixture.seed_population(lambda sql: calls.append(sql) or '0', 'crt_test', None, 1201)
        inserts=[s for s in calls if s.startswith('INSERT')]
        self.assertEqual(len(inserts), 2)
        self.assertTrue(all('ON DUPLICATE KEY UPDATE delivery_id=delivery_id' in s for s in inserts))
        self.assertTrue(all('DELETE ' not in s and 'ALTER ' not in s for s in calls))


class ResolvedFixtureTests(unittest.TestCase):
    def test_predecessor_is_distinct_older_and_idempotent(self):
        calls=[]
        row={'historyId':'11111111-1111-4111-8111-111111111111','fingerprint':'aabb'}
        def query(sql):
            calls.append(sql)
            return '1'
        ident=fixture.seed_resolved_predecessor(query,'crt_test',row)
        self.assertEqual(ident,fixture.receipt_id('crt_test',row['historyId'],'predecessor'))
        self.assertNotEqual(ident,row['historyId'])
        self.assertIn("'resolved'",calls[0])
        self.assertIn('INTERVAL 1 DAY',calls[0])
        self.assertIn('previous.ID IS NULL',calls[0])
        self.assertIn('corrtest_fixture',calls[-1])

@unittest.skipUnless(os.environ.get('OSC409_MYSQL_DEFAULTS_FILE'), 'requires isolated MySQL client defaults file')
class MySQLFixtureTests(unittest.TestCase):
    def test_converted_literals_match_oscar_collation(self):
        # Reproduces ERROR 1267 on clients whose utf8mb4 default is 0900_ai_ci.
        sql = """CREATE TEMPORARY TABLE osc409_quote_test (value VARCHAR(255) COLLATE utf8mb4_unicode_ci);
INSERT INTO osc409_quote_test VALUES (CONVERT(X'636166c3a9' USING utf8mb4));
SELECT COUNT(*) FROM osc409_quote_test WHERE value=""" + fixture.quote('café') + ';'
        result = subprocess.run(['mysql', '--defaults-extra-file=' + os.environ['OSC409_MYSQL_DEFAULTS_FILE'],
                                 '--batch', '--skip-column-names', '--database=oscar'],
                                input=sql, text=True, capture_output=True, timeout=30)
        self.assertEqual(result.returncode, 0, 'MySQL collation regression failed; inspect database privately')
        self.assertEqual(result.stdout.strip(), '1')

if __name__ == '__main__': unittest.main()
