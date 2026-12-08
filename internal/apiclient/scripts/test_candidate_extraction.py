"""Pure source/code checks; never compile or execute the JavaScript candidate."""
import hashlib
import json
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[3]
SOURCE = Path('/Users/otto-dev/claude_ade/crates/otto-apiclient/src/scripts.rs')
TARGET = ROOT / 'support/sql-ast/src/apiclient_script.rs'
PROOF = Path(__file__).with_name('candidate-source-provenance.json')
SOURCE_SHA = '182febc8ca50d2fd5da420120b7a66ade56df1d4d38fb1ee282a597941fcc753'

# Complete declarations/functions, including the original JS string literals.
SPANS = [
    ('engine', '/// Mutable request view', '/// argv[1]'),
    ('child_arg_timeout', '/// argv[1]', '/// Scripts running at once'),
    ('memory_constants', '/// Memory one script child', 'static SCRIPT_HOST:'),
    ('child_protocol_and_limits', '/// One script job, as sent', 'fn failed(error:'),
]

def source_spans():
    src = SOURCE.read_text()
    return [(name, src[src.index(start):src.index(end)]) for name, start, end in SPANS]

class CandidateExtraction(unittest.TestCase):
    def test_frozen_source_identity(self):
        self.assertEqual(hashlib.sha256(SOURCE.read_bytes()).hexdigest(), SOURCE_SHA)

    def test_complete_source_regions_preserved_byte_for_byte(self):
        target = TARGET.read_text()
        for name, block in source_spans():
            with self.subTest(region=name):
                self.assertEqual(target.count(block), 1)

    def test_child_limits_precede_input_and_context(self):
        target = TARGET.read_text()
        wrapper = target[target.index('pub fn run_child() -> bool {'):]
        self.assertIn('#[cfg(unix)]', wrapper)
        self.assertLess(wrapper.index('limit_child_resources()'), wrapper.index('child_main()'))
        self.assertNotIn('Context::', wrapper)
        self.assertNotIn('run_jobs', target)
        self.assertNotIn('tokio::', target)
        self.assertNotIn('set_script_host', target)

    def test_frozen_provenance_matches_full_source_and_candidate(self):
        proof = json.loads(PROOF.read_text())
        self.assertEqual(proof['source_sha256'], SOURCE_SHA)
        self.assertEqual(proof['candidate_sha256'], hashlib.sha256(TARGET.read_bytes()).hexdigest())
        self.assertEqual(proof['regions'], [dict(name=n, bytes=len(b.encode()), sha256=hashlib.sha256(b.encode()).hexdigest()) for n,b in source_spans()])
        self.assertEqual(proof['verification_scope'], 'code-only; no compiler or VM execution')

if __name__ == '__main__':
    unittest.main()
