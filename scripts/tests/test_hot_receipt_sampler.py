import importlib.util
from pathlib import Path
import unittest

path = Path(__file__).parents[1] / 'hot_receipt_sampler.py'
spec = importlib.util.spec_from_file_location('hot_receipt_sampler', path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

class ReceiptSamplerTests(unittest.TestCase):
    def test_query_uses_recent_receipt_index_and_never_locks(self):
        sql = module.receipt_query(['a', 'b'], '2026-12-01 12:00:00.000000', ['fixture'])
        self.assertIn('ix_AM_AlertHistoryWriteReceipt_created_at', sql)
        self.assertIn('created_at >=', sql)
        self.assertIn("state='complete'", sql)
        self.assertIn('managed_execution_id IS NULL', sql)
        self.assertIn('request_digest NOT IN', sql)
        self.assertNotIn('FOR SHARE', sql)
        self.assertNotIn('FOR UPDATE', sql)
        self.assertNotIn('INSERT', sql)
        self.assertNotIn('DELETE', sql)

    def test_missing_history_is_not_reported_as_zero_receipts(self):
        with self.assertRaises(ValueError):
            module.count_rows(['a', 'b'], ['a'], [])
        self.assertEqual(module.count_rows(['a', 'b'], ['a', 'b'], ['a\t3']),
                         [{'historyId': 'a', 'completed': 3}, {'historyId': 'b', 'completed': 0}])
