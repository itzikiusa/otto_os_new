"""Actual syntax-leaf probe; isolated synthetic inputs, never user data.

Reports worker-only sampled RSS/CPU and sequential mixed latency. This does not
measure Go queue contention, the desktop, or full-application acceptance.
"""
import hashlib
import json
import pathlib
import statistics
import subprocess
import sys
import threading
import time

from wire import SyntaxWorker

binary = pathlib.Path(sys.argv[1]).resolve()
worker = SyntaxWorker(binary)
samples, calls = [], []
done = threading.Event()
started = time.monotonic()


def sample(stage):
    raw = subprocess.check_output(
        ['/bin/ps', '-o', 'rss=,time=', '-p', str(worker.process.pid)], text=True
    ).strip().split()
    row = {'stage': stage, 'elapsed_seconds': time.monotonic() - started,
           'rss_bytes': int(raw[0]) * 1024, 'cpu_time': raw[1]}
    samples.append(row)
    return row


def monitor():
    while not done.wait(0.05):
        sample('active-or-idle-sample')


def call(name, request, expected=None):
    begin = time.monotonic()
    response = worker.request(request)
    elapsed = time.monotonic() - begin
    if 'error' in response:
        raise AssertionError((name, response))
    if expected is not None and response['result'] != expected:
        raise AssertionError((name, response, expected))
    calls.append({'case': name, 'elapsed_seconds': elapsed})
    sample(name)


timer = threading.Timer(45, worker.process.kill)
timer.start()
thread = threading.Thread(target=monitor, daemon=True)
thread.start()
success = False
try:
    call('hello', {'op': 'hello'})
    for name, pattern, body, matched, error in [
        ('ordinary', 'value=[0-9]+', 'value=12345', True, None),
        ('unicode', r'\p{Greek}+', 'αβγ' * 10000, True, None),
        ('one-MiB-haystack', 'needle$', 'x' * ((1 << 20) - 6) + 'needle', True, None),
        ('invalid-pattern', '[', '', None, 'invalid regular expression'),
        ('compiled-limit', r'\w{1000}', 'value', None, 'invalid regular expression'),
    ]:
        call(name, {'op': 'regex_is_match', 'pattern': pattern, 'haystack': body},
             {'regex_version': '1.13.1', 'matched': matched, 'error': error})
    for index in range(100):
        call('mixed-sql', {'op': 'parse', 'dialect': 'generic', 'sql': 'SELECT 1'})
        call('mixed-regex', {'op': 'regex_is_match', 'pattern': r'\p{Greek}+', 'haystack': 'αβγ'},
             {'regex_version': '1.13.1', 'matched': True, 'error': None})
    sample('idle-start')
    done.wait(3)
    sample('idle-end-3s')
    success = True
finally:
    done.set()
    thread.join()
    timer.cancel()
    worker.close()

report = {
    'scope': __doc__.strip(), 'success': success, 'binary': str(binary),
    'binary_sha256': hashlib.sha256(binary.read_bytes()).hexdigest(),
    'worker_pid': worker.process.pid, 'close_exit': worker.process.returncode,
    'reaped_after_close': worker.process.poll() is not None,
    'sample_period_seconds': 0.05,
    'sampled_peak_worker_rss_bytes': max(x['rss_bytes'] for x in samples),
    'samples': samples, 'calls': calls,
    'mixed_latency_seconds': {
        kind: {'median': statistics.median(x['elapsed_seconds'] for x in calls if x['case'] == kind),
               'maximum': max(x['elapsed_seconds'] for x in calls if x['case'] == kind)}
        for kind in ['mixed-sql', 'mixed-regex']
    },
}
output = pathlib.Path(__file__).with_name('regex-resources.json')
output.write_text(json.dumps(report, indent=2) + '\n')
print(json.dumps({k: v for k, v in report.items() if k not in ['calls', 'samples']}, indent=2))
