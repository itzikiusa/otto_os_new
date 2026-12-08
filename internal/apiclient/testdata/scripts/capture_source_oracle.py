#!/usr/bin/env python3
"""Capture the frozen-source script module using the reviewed confined harness."""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--case-id')
    args = parser.parse_args()
    output = args.output.resolve()
    if not output.is_relative_to(ROOT / 'reports/local') or output.exists():
        parser.error('output must be new and inside reports/local')
    provenance_path = ROOT / 'reports/local/script-source-oracle-build-provenance.json'
    provenance = json.loads(provenance_path.read_text())
    if provenance['source_package_feature_differences'] or not provenance['source_package_versions_and_checksums_equal']:
        parser.error('source dependency feature/lock verification is incomplete')
    spec = importlib.util.spec_from_file_location('confined_script_capture', HERE / 'capture_installed_oracle.py')
    harness = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(harness)
    for relative, digest in provenance['hashes'].items():
        if harness.sha256_file(ROOT / relative) != digest:
            parser.error('build evidence changed: ' + relative)
    for entry in provenance['source_files']:
        if harness.sha256_file(Path('/Users/otto-dev/claude_ade') / entry['path']) != entry['sha256']:
            parser.error('frozen source changed: ' + entry['path'])
    binary = ROOT / '.cache/rust/sql-ast/debug/otto-script-source-oracle'
    harness.BINARY = binary
    harness.EXPECTED_BINARY_BYTES = binary.stat().st_size
    identity = harness.binary_identity(provenance['hashes'][str(binary.relative_to(ROOT))])
    identity['version_identity'] = 'frozen-source module; source-locked feature closure'
    _, cases = harness.load_cases(args.case_id)
    os.umask(0o077)
    artifacts = output.with_suffix('.artifacts')
    artifacts.mkdir(exist_ok=False)
    report = {'oracle_basis': 'frozen-source-script-module', 'binary': identity,
              'build_provenance_sha256': harness.sha256_file(provenance_path),
              'capture_harness_sha256': harness.sha256_file(HERE / 'capture_installed_oracle.py'),
              'source_driver_sha256': harness.sha256_file(Path(__file__)),
              'cases': [], 'limitations': ['Semantic captures do not certify the nine separate process/capability obligations.']}
    started = time.monotonic()
    deadline = started + 180
    with tempfile.TemporaryDirectory(prefix='otto-script-source-', dir='/private/tmp') as private:
        for case in cases:
            if time.monotonic() >= deadline:
                break
            record = harness.capture_case(case, Path(private), artifacts, 12, deadline)
            record.update(oracle_basis=report['oracle_basis'], current_source_identity_proven=True)
            report['cases'].append(record)
            stderr = (artifacts / case['id'] / 'stderr.bin').read_bytes()
            if any(line.startswith(b'sandbox-exec:') for line in stderr.split(b'\n')):
                report['stopped_reason'] = 'sandbox rejected; no unsandboxed fallback'
                break
    report['elapsed_seconds'] = time.monotonic() - started
    report['capture_complete'] = len(report['cases']) == len(cases) and all(r['harness_failure'] is None for r in report['cases'])
    with output.open('x') as destination:
        json.dump(report, destination, ensure_ascii=True, indent=2)
        destination.write('\n')
    print(json.dumps({'report': str(output), 'captured': len(report['cases']), 'capture_complete': report['capture_complete']}))
    return 0 if report['capture_complete'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
