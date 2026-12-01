#!/usr/bin/env python3
"""Forward operator JSONL samples through a local CorrTest connection or SSH tunnel."""
import argparse
import http.cookiejar
import json
import re
import sys
import urllib.parse
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--controller-url', required=True)
    parser.add_argument('--run-id', required=True)
    args = parser.parse_args()
    base = args.controller_url.rstrip('/')
    url = urllib.parse.urlsplit(base)
    if url.scheme != 'http' or url.hostname not in ('localhost', '127.0.0.1', '::1') or url.username or url.password or url.path or url.query or url.fragment:
        raise ValueError('use the local controller or an SSH tunnel on loopback')
    if not re.fullmatch(r'crt_[A-Za-z0-9_-]{1,76}', args.run_id):
        raise ValueError('invalid run ID')
    client = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
    with client.open(base+'/runs/'+args.run_id, timeout=10) as response:
        page = response.read().decode()
    token = re.search(r'name="csrf_token" value="([^"]+)"', page)
    if not token:
        raise ValueError('active run CSRF token unavailable')
    for line in sys.stdin:
        if len(line) > 60000:
            raise ValueError('sample exceeds request bound')
        sample = json.loads(line)
        if sample.get('runId') != args.run_id:
            raise ValueError('foreign sample run')
        data = urllib.parse.urlencode({'csrf_token': token.group(1), 'receipt_sample': line}).encode()
        request = urllib.request.Request(base+'/runs/'+args.run_id+'/receipt-sample', data=data, headers={'Origin': base})
        with client.open(request, timeout=10) as response:
            if response.status != 204:
                raise ValueError('sample was not accepted')
        print('Accepted receipt sample', sample.get('sequence'), file=sys.stderr)


if __name__ == '__main__':
    try:
        main()
    except Exception as error:
        print(f'Receipt submission stopped: {type(error).__name__}', file=sys.stderr)
        sys.exit(1)
