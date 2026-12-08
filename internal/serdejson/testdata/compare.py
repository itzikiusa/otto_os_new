#!/usr/bin/env python3
"""Compare synthetic pinned-source oracle/probe reports. Missing cases fail."""
import argparse
import json
from pathlib import Path


def index(rows):
    out = {}
    for row in rows:
        identity = row['id']
        if identity in out:
            raise ValueError(f'duplicate vector ID: {identity}')
        out[identity] = row
    if not out:
        raise ValueError('empty vector report')
    return out


def normalized(result):
    if result['category'] == 'ok':
        return {'category': 'ok'}
    # Axum intentionally maps Serde Eof and Syntax to the same HTTP rejection.
    # Keep error wording, path and byte positions exact; do not normalize them.
    return {key: ('syntax' if key == 'category' and value == 'eof' else '' if key == 'path' and value == '.' else value)
            for key, value in result.items() if key != 'value'}


def compare(source, rewrite):
    expected, actual = index(source), index(rewrite)
    errors = []
    for identity in sorted(expected.keys() | actual.keys()):
        if identity not in expected or identity not in actual:
            errors.append({'id': identity, 'error': 'missing or unexpected vector'})
        elif expected[identity]['schema'] != actual[identity]['schema'] or normalized(expected[identity]['result']) != normalized(actual[identity]['result']):
            errors.append({'id': identity, 'source': expected[identity], 'rewrite': actual[identity]})
    return errors


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--source', type=Path, required=True)
    p.add_argument('--rewrite', type=Path, required=True)
    args = p.parse_args()
    try:
        source = [json.loads(line) for line in args.source.read_text().splitlines()]
        rewrite = [json.loads(line) for line in args.rewrite.read_text().splitlines()]
        differences = compare(source, rewrite)
    except (OSError, ValueError, KeyError, TypeError) as exc:
        print(json.dumps({'passed': False, 'error': str(exc)}))
        return 1
    print(json.dumps({'passed': not differences, 'source_vectors': len(source), 'rewrite_vectors': len(rewrite), 'differences': differences}, indent=2))
    return int(bool(differences))


if __name__ == '__main__':
    raise SystemExit(main())
