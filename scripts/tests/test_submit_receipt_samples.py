import http.server
import json
from pathlib import Path
import subprocess
import sys
import threading
import unittest
import urllib.parse


class ReceiptSubmissionTests(unittest.TestCase):
    def test_loopback_submission_carries_csrf_and_rejects_foreign_run(self):
        posted = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                self.send_response(200)
                self.send_header('Set-Cookie', 'corrtest_csrf=test-cookie')
                self.end_headers()
                self.wfile.write(b'<input name="csrf_token" value="test-token">')

            def do_POST(self):
                body = urllib.parse.parse_qs(self.rfile.read(int(self.headers['Content-Length'])).decode())
                posted.append((self.path, body, self.headers['Origin'], self.headers['Cookie']))
                self.send_response(204)
                self.end_headers()

        server = http.server.HTTPServer(('127.0.0.1', 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        base = f'http://127.0.0.1:{server.server_port}'
        command = [sys.executable, str(Path(__file__).parents[1] / 'submit_receipt_samples.py'),
                   '--controller-url', base, '--run-id', 'crt_test']
        try:
            result = subprocess.run(command, input=json.dumps({'runId': 'crt_test', 'sequence': 1})+'\n', text=True, capture_output=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(len(posted), 1)
            self.assertEqual(posted[0][0], '/runs/crt_test/receipt-sample')
            self.assertEqual(posted[0][1]['csrf_token'], ['test-token'])
            self.assertEqual(posted[0][2], base)
            self.assertIn('corrtest_csrf=test-cookie', posted[0][3])
            result = subprocess.run(command, input=json.dumps({'runId': 'crt_foreign'})+'\n', text=True, capture_output=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(len(posted), 1)
        finally:
            server.shutdown()
            thread.join()
            server.server_close()
