"""Code-only regression tests; coordinator executes these, never the helper here."""
import importlib.util
from pathlib import Path
import unittest
from unittest import mock

SPEC = importlib.util.spec_from_file_location("oracle_capture", Path(__file__).with_name("capture_installed_oracle.py"))
oracle = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(oracle)


class CapturePolicyTests(unittest.TestCase):
    def test_only_reviewed_synthetic_jobs_are_loaded(self):
        corpus, cases = oracle.load_cases(None)
        self.assertEqual(len(cases), 53)
        self.assertEqual(corpus["source"]["boa_engine"], "0.22.0")
        self.assertEqual([c["id"] for c in oracle.load_cases("source-empty")[1]], ["source-empty"])
        with self.assertRaises(ValueError):
            oracle.load_cases("not-a-reviewed-case")

    def test_environment_never_inherits_parent_profile_or_tokens(self):
        with mock.patch.dict("os.environ", {"OTTO_TOKEN": "synthetic", "HOME": "/forbidden"}):
            env = oracle.child_environment(Path("/private/tmp/fixture/home"), Path("/private/tmp/fixture/tmp"))
        self.assertEqual(set(env), {"HOME", "CFFIXED_USER_HOME", "TMPDIR"})
        self.assertNotIn("synthetic", env.values())
        self.assertNotIn("/forbidden", env.values())

    def test_sandbox_has_no_profile_or_network_grants(self):
        profile = oracle.sandbox_profile(Path("/private/tmp/private-fixture"))
        self.assertIn("(deny default)", profile)
        self.assertIn("(deny network*)", profile)
        self.assertNotIn("allow network", profile)
        self.assertNotIn("allow mach-lookup", profile)
        self.assertNotIn("allow process-fork", profile)
        self.assertNotIn('(subpath "/System")', profile)  # Data volume can contain real homes.
        self.assertNotIn("/Users/", profile)
        self.assertNotIn("(allow file-read*)", profile)
        self.assertIn('(allow process-exec (literal "/Applications/Otto.app/Contents/MacOS/ottod"))', profile)
        with self.assertRaises(ValueError):
            oracle.sbpl_string("invalid\npath")

    def test_comparison_preserves_missing_null_types_and_array_order(self):
        self.assertTrue(oracle.compare_subset({}, {"error": None}))
        self.assertTrue(oracle.compare_subset({"value": True}, {"value": 1}))
        self.assertTrue(oracle.compare_subset([1, 2], [2, 1]))
        self.assertEqual(oracle.compare_subset({"a": None, "extra": 2}, {"a": None}), [])

    def test_dyld_bootstrap_opens_only_root_and_maps_existing_library_scope(self):
        profile = oracle.sandbox_profile(Path("/private/tmp/private-fixture"))
        # Apple's dyld-support.sb identifies this literal openat root as required
        # by libignition; literal "/" grants no descendant file contents.
        self.assertIn('(allow file-read* file-test-existence (literal "/"))', profile)
        mappings = next(line for line in profile.splitlines() if line.startswith('(allow file-map-executable '))
        for path in ['/System/Library', '/usr/lib', '/Applications/Otto.app/Contents/Frameworks']:
            self.assertIn('(subpath "' + path + '")', mappings)
        self.assertIn('(literal "' + str(oracle.BINARY) + '")', mappings)
        self.assertNotIn('/private/tmp', mappings)
        self.assertNotIn('(subpath "/")', profile)
        self.assertNotIn('(import ', profile)
        self.assertNotIn('allow mach-', profile)

    def test_reaped_pid_is_not_signalled_but_live_group_is_killed_and_reaped(self):
        proc = mock.Mock(pid=123, returncode=0)
        measured = object()
        with mock.patch.object(oracle, "kill_group") as kill, mock.patch.object(oracle, "reap", return_value=(-9, measured)) as reap:
            self.assertIsNone(oracle.stop_and_reap(proc))
            kill.assert_not_called()
            reap.assert_not_called()
            proc.returncode = None
            self.assertIs(oracle.stop_and_reap(proc), measured)
            kill.assert_called_once_with(123)
            reap.assert_called_once_with(proc)

    def test_one_refused_limit_does_not_abort_or_hide_other_limit_results(self):
        writes=[]
        with mock.patch.object(oracle.resource,"getrlimit",return_value=(-1,-1)), mock.patch.object(oracle.resource,"setrlimit",side_effect=[OSError(22,"synthetic refusal"),ValueError("synthetic hard-limit refusal"),None]) as limits, mock.patch.object(oracle.os,"write",side_effect=lambda _fd,data:writes.append(data) or len(data)):
            oracle.apply_limits()
        self.assertEqual(limits.call_count,3)
        observed=oracle.limiter_observations(b"".join(writes))
        self.assertEqual([item["name"] for item in observed],["RLIMIT_CORE","RLIMIT_CPU","RLIMIT_DATA"])
        self.assertEqual([item["applied"] for item in observed],[False,False,True])
        self.assertIn("synthetic refusal",observed[0]["refusal"])
        self.assertIn("synthetic hard-limit refusal",observed[1]["refusal"])

    def test_invalid_json_constants_and_trailing_data_are_rejected(self):
        for raw in [b'{"n":NaN}', b'{}{}', b'\xff']:
            with self.assertRaises((ValueError, UnicodeError)):
                oracle.strict_json(raw)


if __name__ == "__main__":
    unittest.main()
