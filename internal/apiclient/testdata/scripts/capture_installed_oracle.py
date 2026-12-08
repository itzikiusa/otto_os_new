#!/usr/bin/env python3
"""Capture synthetic script-helper outcomes from the installed Otto binary.

CODE-ONLY DELIVERABLE: execution belongs to the coordinator. This is an
installed-baseline observation, never proof of current-source/Boa0.22 identity.
No daemon mode, unsandboxed fallback, shell, runtime discovery or profile input.
"""
from __future__ import annotations

import argparse
import datetime
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import resource
import selectors
import signal
import subprocess
import sys
import tempfile
import time

BINARY = Path("/Applications/Otto.app/Contents/MacOS/ottod")
EXPECTED_BINARY_BYTES = 251802608
HELPER_ARG = "apiclient-script"
SANDBOX = Path("/usr/bin/sandbox-exec")
PS = "/bin/ps"
CORPUS = Path(__file__).with_name("corpus.json")
EXPECTED_CORPUS_SHA256 = "6d88bd18dab65f8922c6e5fb0261e1daa65a91c709618af875a144249b51cd31"
REWRITE_ROOT = Path(__file__).resolve().parents[4]
REPORT_ROOT = REWRITE_ROOT / "reports" / "local"
STDOUT_LIMIT = 32 * 1024 * 1024
STDERR_LIMIT = 64 * 1024
RSS_LIMIT = 512 * 1024 * 1024


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def binary_identity(expected_hash: str | None) -> dict:
    before = BINARY.stat()
    if not BINARY.is_file() or before.st_size != EXPECTED_BINARY_BYTES:
        raise ValueError("installed binary size changed; coordinator must inspect it again")
    digest = hashlib.sha256()
    found_helper = False
    tail = b""
    with BINARY.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
            found_helper |= HELPER_ARG.encode() in tail + chunk
            tail = chunk[-len(HELPER_ARG):]
    after = BINARY.stat()
    if (before.st_ino, before.st_size, before.st_mtime_ns) != (
        after.st_ino, after.st_size, after.st_mtime_ns
    ):
        raise ValueError("installed binary changed while hashing")
    actual_hash = digest.hexdigest()
    if not found_helper or expected_hash and expected_hash != actual_hash:
        raise ValueError("installed helper literal/hash guard failed")
    return {
        "path": str(BINARY), "bytes": before.st_size, "sha256": actual_hash,
        "mtime_ns": before.st_mtime_ns, "helper_literal_present": found_helper,
        "version_identity": "installed-baseline; current-source and Boa version unproven",
    }


def strict_json(raw: bytes):
    def invalid_constant(value):
        raise ValueError("non-JSON numeric token: " + value)
    return json.loads(raw.decode("utf-8"), parse_constant=invalid_constant)


def load_cases(case_id: str | None) -> tuple[dict, list[dict]]:
    if sha256_file(CORPUS) != EXPECTED_CORPUS_SHA256:
        raise ValueError("reviewed synthetic corpus hash changed")
    corpus = strict_json(CORPUS.read_bytes())
    cases = corpus["cases"]
    if len(cases) != 53:
        raise ValueError("expected the reviewed 53-case synthetic corpus")
    seen = set()
    for case in cases:
        name = case["id"]
        if not re.fullmatch(r"[a-z0-9-]+", name) or name in seen:
            raise ValueError("invalid/duplicate corpus id")
        seen.add(name)
        if case["kind"] not in ("pre", "post") or not isinstance(case["code"], str):
            raise ValueError("invalid helper job kind/code")
        if not isinstance(case["ctx"], dict) or "vars" not in case["ctx"]:
            raise ValueError("invalid helper context")
    if case_id is not None:
        if case_id not in seen:
            raise ValueError("case-id must be one reviewed synthetic case")
        cases = [case for case in cases if case["id"] == case_id]
    return corpus, cases


def sbpl_string(value: Path | str) -> str:
    value = str(value)
    if any(ord(char) < 32 for char in value):
        raise ValueError("control character in sandbox path")
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def sandbox_profile(private_case: Path) -> str:
    # Fail closed: no profile read, network, Mach-service lookup or executable
    # other than the inspected helper. System libraries and private scratch only.
    libraries = [
        '(subpath "/System/Library")', '(subpath "/usr/lib")',
        '(subpath "/System/Volumes/Preboot/Cryptexes/OS/System/Library")',
        '(subpath "/System/Volumes/Preboot/Cryptexes/OS/usr/lib")',
        '(subpath "/Library/Apple/System/Library")',
        '(subpath "/Applications/Otto.app/Contents/Frameworks")',
    ]
    executable = "(literal " + sbpl_string(BINARY) + ")"
    reads = libraries + [
        '(literal "/dev/null")', '(literal "/dev/urandom")',
        '(literal "/dev/random")',
        executable,
        "(subpath " + sbpl_string(private_case) + ")",
    ]
    return "\n".join([
        "(version 1)", "(deny default)",
        "(allow process-exec (literal " + sbpl_string(BINARY) + "))",
        "(allow signal (target self))", "(allow sysctl-read)",
        # Metadata does not grant file contents; dyld needs directory traversal.
        "(allow file-read-metadata)",
        # Apple's dyld-support.sb: libignition opens this literal directory as
        # its openat root. This does not permit reading descendant contents.
        '(allow file-read* file-test-existence (literal "/"))',
        "(allow file-read* " + " ".join(reads) + ")",
        # Permit loading only existing library scopes and the inspected helper;
        # private scratch stays non-executable. No system.sb/Mach expansion.
        "(allow file-map-executable " + " ".join(libraries + [executable]) + ")",
        "(allow file-write* (subpath " + sbpl_string(private_case) + "))",
        '(allow file-write-data (literal "/dev/null"))',
        "(deny network*)", "",
    ])


def child_environment(home: Path, tmp: Path) -> dict[str, str]:
    # No inherited HOME, Otto variables, tokens, proxy settings, loader overrides,
    # PATH, locale, XDG roots or production TMPDIR. All executables are absolute.
    return {"HOME": str(home), "CFFIXED_USER_HOME": str(home), "TMPDIR": str(tmp)}


LIMIT_DIAGNOSTIC = b"OTTO_ORACLE_LIMIT "


def apply_limits() -> None:
    # Source pre-exec limits are best effort. Record each refusal independently
    # rather than aborting before sandbox-exec has even started. The parent
    # retains its RSS/wall/group bounds and never removes confinement.
    for name, limit, requested in (
        ("RLIMIT_CORE", resource.RLIMIT_CORE, 0),
        ("RLIMIT_CPU", resource.RLIMIT_CPU, 15),
        ("RLIMIT_DATA", resource.RLIMIT_DATA, RSS_LIMIT),
    ):
        observation = {"name": name, "requested": [requested, requested], "applied": False}
        try:
            observation["before"] = list(resource.getrlimit(limit))
            resource.setrlimit(limit, (requested, requested))
            observation["after"] = list(resource.getrlimit(limit))
            observation["applied"] = True
        except (OSError, ValueError) as error:
            observation["refusal"] = type(error).__name__ + ": " + str(error)
        try:
            os.write(2, LIMIT_DIAGNOSTIC + json.dumps(observation, separators=(",", ":")).encode() + b"\n")
        except OSError:
            pass  # Diagnostics failing must not turn best-effort limits into a startup crash.


def limiter_observations(stderr: bytes) -> list[dict]:
    observations = []
    for line in stderr.splitlines():
        if line.startswith(LIMIT_DIAGNOSTIC):
            try:
                observations.append(strict_json(line[len(LIMIT_DIAGNOSTIC):]))
            except (ValueError, UnicodeError):
                observations.append({"diagnostic_decode_failed": True})
    return observations


def probe_limits() -> dict:
    # Explicit harmless-child probe. No installed binary, daemon/helper command,
    # network client or user profile is invoked; the environment is still fresh.
    with tempfile.TemporaryDirectory(prefix="otto-limit-probe-", dir="/private/tmp") as temporary:
        root = Path(temporary)
        home, cwd, tmp = [root / name for name in ("home", "cwd", "tmp")]
        for directory in (home, cwd, tmp):
            directory.mkdir(mode=0o700)
        started = time.monotonic()
        proc = subprocess.Popen(["/usr/bin/true"], stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                env=child_environment(home, tmp), cwd=cwd,
                                close_fds=True, start_new_session=True,
                                preexec_fn=apply_limits)
        try:
            stdout, stderr = proc.communicate(timeout=3)
        finally:
            if proc.returncode is None:
                kill_group(proc.pid)
                proc.communicate(timeout=3)
        return {"oracle_basis": "resource-limiter-probe-only",
                "installed_binary_executed": False, "argv": ["/usr/bin/true"],
                "returncode": proc.returncode, "elapsed_seconds": time.monotonic() - started,
                "limiter_observations": limiter_observations(stderr),
                "stdout_bytes": len(stdout), "stderr_sha256": hashlib.sha256(stderr).hexdigest()}


def rss_bytes(pid: int) -> int | None:
    try:
        result = subprocess.run(
            [PS, "-o", "rss=", "-p", str(pid)],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            timeout=0.3, check=False, env={}, close_fds=True,
        )
        if result.returncode == 0 and result.stdout.strip().isdigit():
            return int(result.stdout.strip()) * 1024
    except (OSError, subprocess.TimeoutExpired):
        pass
    return None


def kill_group(pid: int) -> None:
    try:
        os.killpg(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


def reap(proc: subprocess.Popen) -> tuple[int, object]:
    while True:
        try:
            _, status, usage = os.wait4(proc.pid, 0)
            proc.returncode = os.waitstatus_to_exitcode(status)
            return proc.returncode, usage
        except InterruptedError:
            continue


def stop_and_reap(proc: subprocess.Popen):
    # An unreaped child still owns its PID/group. A reaped PID may already have
    # been recycled into an unrelated process; the sandbox denies descendants.
    if proc.returncode is None:
        kill_group(proc.pid)
        return reap(proc)[1]
    return None


def usage_record(usage) -> dict:
    # wait4 is per specific child, not cumulative RUSAGE_CHILDREN (which would
    # mix the parent's ps samplers into the measured installed helper).
    return {
        "user_cpu_seconds": usage.ru_utime, "system_cpu_seconds": usage.ru_stime,
        "peak_rss_bytes": int(usage.ru_maxrss),  # Darwin reports bytes.
        "minor_faults": usage.ru_minflt, "major_faults": usage.ru_majflt,
        "voluntary_context_switches": usage.ru_nvcsw,
        "involuntary_context_switches": usage.ru_nivcsw,
    }


def compare_subset(actual, expected, path="$") -> list[str]:
    if isinstance(expected, dict):
        if not isinstance(actual, dict):
            return [path + ": expected object"]
        failures = []
        for key, value in expected.items():
            if key not in actual:
                failures.append(path + "." + key + ": missing")
            else:
                failures.extend(compare_subset(actual[key], value, path + "." + key))
        return failures
    if isinstance(expected, list):
        if not isinstance(actual, list) or len(actual) != len(expected):
            return [path + ": array length/type differs"]
        return [failure for i, value in enumerate(expected)
                for failure in compare_subset(actual[i], value, path + "[" + str(i) + "]")]
    # Python bool/int equality would incorrectly equate true with 1.
    if type(actual) is not type(expected) or actual != expected:
        return [path + ": exact value/type differs"]
    return []


def capture_case(case: dict, private_root: Path, artifact_root: Path,
                 timeout_seconds: float, absolute_deadline: float) -> dict:
    scratch = private_root / case["id"]
    scratch.mkdir(mode=0o700)
    home, cwd, tmp = [scratch / name for name in ("home", "cwd", "tmp")]
    for directory in (home, cwd, tmp):
        directory.mkdir(mode=0o700)
    artifacts = artifact_root / case["id"]
    artifacts.mkdir(mode=0o700)
    profile = sandbox_profile(scratch)
    profile_path = scratch / "helper.sb"
    profile_path.write_text(profile, encoding="utf-8")
    (artifacts / "sandbox.sb").write_text(profile, encoding="utf-8")
    payload = json.dumps({key: case[key] for key in ("kind", "code", "ctx")},
                         ensure_ascii=True, separators=(",", ":")).encode()
    (artifacts / "stdin.json").write_bytes(payload)
    argv = [str(SANDBOX), "-f", str(profile_path), str(BINARY), HELPER_ARG]
    # The only command branch. Never invoke ottod without the literal helper arg.
    record = {"id": case["id"], "oracle_basis": "installed-baseline",
              "current_source_identity_proven": False, "argv": argv,
              "environment_keys": ["CFFIXED_USER_HOME", "HOME", "TMPDIR"],
              "stdin_sha256": hashlib.sha256(payload).hexdigest(),
              "sandbox_sha256": hashlib.sha256(profile.encode()).hexdigest()}
    started = time.monotonic()
    proc = None
    selector = selectors.DefaultSelector()
    output = {"stdout": bytearray(), "stderr": bytearray()}
    usage = None
    reason = None
    samples = 0
    rss_misses = 0
    sampled_peak = 0
    try:
        proc = subprocess.Popen(
            argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            cwd=cwd, env=child_environment(home, tmp), close_fds=True,
            start_new_session=True, preexec_fn=apply_limits, bufsize=0,
        )
        record["pid"] = proc.pid
        for name, stream in (("stdin", proc.stdin), ("stdout", proc.stdout), ("stderr", proc.stderr)):
            os.set_blocking(stream.fileno(), False)
            selector.register(stream, selectors.EVENT_WRITE if name == "stdin" else selectors.EVENT_READ, name)
        pending = memoryview(payload)
        deadline = min(started + timeout_seconds, absolute_deadline)
        next_rss = started
        while True:
            now = time.monotonic()
            if now >= deadline:
                reason = "harness_timeout"
                break
            waited, status, child_usage = os.wait4(proc.pid, os.WNOHANG)
            if waited:
                proc.returncode = os.waitstatus_to_exitcode(status)
                usage = child_usage
                # Drain remaining pipe bytes without waiting for another process.
                for name, stream in (("stdout", proc.stdout), ("stderr", proc.stderr)):
                    while True:
                        try:
                            chunk = os.read(stream.fileno(), 65536)
                        except (BlockingIOError, OSError):
                            break
                        if not chunk:
                            break
                        limit = STDOUT_LIMIT if name == "stdout" else STDERR_LIMIT
                        if len(output[name]) + len(chunk) > limit:
                            reason = "harness_" + name + "_limit"
                        output[name].extend(chunk[:max(0, limit - len(output[name]))])
                break
            if now >= next_rss:
                measured = rss_bytes(proc.pid)
                next_rss = time.monotonic() + 0.1
                if measured is not None:
                    rss_misses = 0
                    samples += 1
                    sampled_peak = max(sampled_peak, measured)
                    if measured > RSS_LIMIT:
                        reason = "harness_rss_limit"
                        break
                # A missing sample can be an already-exited PID. The next wait4
                # decides; repeated missing samples while alive fail closed.
                else:
                    rss_misses += 1
                    if rss_misses >= 3 and time.monotonic() - started > 0.5:
                        reason = "harness_rss_monitor_unavailable"
                        break
            for key, _ in selector.select(timeout=min(0.05, max(0, deadline - time.monotonic()))):
                stream, name = key.fileobj, key.data
                if name == "stdin":
                    try:
                        sent = os.write(stream.fileno(), pending)
                        pending = pending[sent:]
                    except (BrokenPipeError, OSError):
                        pending = pending[:0]
                    if not pending:
                        selector.unregister(stream)
                        stream.close()  # Source child reads the one job to EOF.
                    continue
                try:
                    chunk = os.read(stream.fileno(), 65536)
                except BlockingIOError:
                    continue
                if not chunk:
                    selector.unregister(stream)
                    continue
                limit = STDOUT_LIMIT if name == "stdout" else STDERR_LIMIT
                if len(output[name]) + len(chunk) > limit:
                    reason = "harness_" + name + "_limit"
                output[name].extend(chunk[:max(0, limit - len(output[name]))])
            if reason:
                break
    except (OSError, subprocess.SubprocessError) as error:
        reason = "harness_spawn_or_io_failure"
        record["harness_error"] = type(error).__name__ + ": " + str(error)
    finally:
        # Also catches KeyboardInterrupt/SystemExit: never leave a helper or a
        # descendant group alive, including a producer stalled at the output cap.
        if proc is not None:
            final_usage = stop_and_reap(proc)
            if final_usage is not None:
                usage = final_usage
            for stream in (proc.stdin, proc.stdout, proc.stderr):
                if stream is not None:
                    stream.close()
        selector.close()
    record.update({"elapsed_seconds": time.monotonic() - started,
                   "returncode": None if proc is None else proc.returncode,
                   "harness_failure": reason, "rss_sample_count": samples,
                   "sampled_peak_rss_bytes": sampled_peak})
    if usage is not None:
        record["resources"] = usage_record(usage)
    for name, raw in output.items():
        (artifacts / (name + ".bin")).write_bytes(raw)
        record[name + "_bytes"] = len(raw)
        record[name + "_sha256"] = hashlib.sha256(raw).hexdigest()
    record["limiter_observations"] = limiter_observations(bytes(output["stderr"]))
    record["outcome"] = None
    if reason is None and proc is not None and proc.returncode == 0:
        try:
            outcome = strict_json(bytes(output["stdout"]))
            if not isinstance(outcome, dict):
                raise ValueError("helper outcome is not an object")
            record["outcome"] = outcome
            record["expected_subset_differences"] = compare_subset(outcome, case.get("expected_subset", {}))
            for predicate in case.get("expected_predicates", []):
                if predicate == {"path": "error", "op": "not_null"} and outcome.get("error") is None:
                    record["expected_subset_differences"].append("$.error: expected non-null")
        except (ValueError, UnicodeError) as error:
            record["harness_failure"] = "helper_output_not_one_valid_json_object"
            record["decode_error"] = str(error)
    elif reason is None:
        record["harness_failure"] = "helper_nonzero_exit"
    if usage is not None and usage.ru_maxrss > RSS_LIMIT:
        record["rss_limit_exceeded_observed_after_exit"] = True
    return record


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True,
                        help="new report path under rewrite reports/local")
    parser.add_argument("--expected-binary-sha256")
    parser.add_argument("--probe-limits", action="store_true", help="run only /usr/bin/true to record resource limit acceptance/refusals")
    parser.add_argument("--case-id", help="one reviewed case for a protected pilot run")
    parser.add_argument("--case-timeout", type=float, default=12.0)
    parser.add_argument("--total-timeout", type=float, default=180.0)
    args = parser.parse_args()
    if platform.system() != "Darwin" or not SANDBOX.is_file():
        parser.error("macOS sandbox-exec is required; no unsandboxed fallback")
    if not 0 < args.case_timeout <= 15 or not 0 < args.total_timeout <= 240:
        parser.error("timeouts must be positive, case<=15s and total<=240s")
    output = args.output.resolve()
    if not output.is_relative_to(REPORT_ROOT.resolve()) or output.exists():
        parser.error("output must be new and under rewrite reports/local")
    if not output.parent.is_dir():
        parser.error("output parent must already exist")
    artifacts = output.with_suffix(".artifacts")
    if artifacts.exists():
        parser.error("artifact directory already exists")
    os.umask(0o077)
    if args.probe_limits:
        report=probe_limits()
        with output.open("x",encoding="utf-8") as destination:
            json.dump(report,destination,indent=2,allow_nan=False);destination.write("\n")
        print(json.dumps({"report":str(output),"probe_returncode":report["returncode"],"installed_binary_executed":False}))
        return 0 if report["returncode"]==0 else 2
    identity = binary_identity(args.expected_binary_sha256)
    corpus, cases = load_cases(args.case_id)
    artifacts.mkdir(mode=0o700)
    report = {
        "schema_version": 1, "oracle_basis": "installed-baseline",
        "current_source_or_boa_version_proven": False,
        "binary": identity, "helper_arg": HELPER_ARG,
        "corpus_sha256": sha256_file(CORPUS), "harness_sha256": sha256_file(Path(__file__)),
        "source_corpus_identity": corpus["source"],
        "platform": {"system": platform.system(), "macos": platform.mac_ver()[0], "machine": platform.machine()},
        "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "selected_case_count": len(cases), "total_corpus_case_count": 53,
        "limits": {"case_seconds": args.case_timeout, "total_seconds": args.total_timeout,
                   "stdout_bytes": STDOUT_LIMIT, "stderr_bytes": STDERR_LIMIT, "rss_bytes": RSS_LIMIT,
                   "cpu_seconds": 15, "rss_parent_poll_seconds": 0.1},
        "artifact_directory": str(artifacts), "cases": [], "capture_complete": False,
        "method_notes": ["fresh private HOME/CWD/TMPDIR per case", "default-deny Seatbelt with no network/profile reads",
                         "wait4 per-child resource usage; ps RSS sampling perturbs wall time",
                         "helper output and harness failures are separate; no fabricated ScriptOutcome"],
    }
    def interrupted(signum, _frame):
        raise KeyboardInterrupt("signal " + str(signum))
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGHUP, interrupted)
    started = time.monotonic()
    deadline = started + args.total_timeout
    try:
        with tempfile.TemporaryDirectory(prefix="otto-script-baseline-", dir="/private/tmp") as temporary:
            for case in cases:
                if time.monotonic() >= deadline:
                    break
                record = capture_case(case, Path(temporary), artifacts, args.case_timeout, deadline)
                report["cases"].append(record)
                # A rejected sandbox profile is not permission to run unconfined.
                stderr = (artifacts / case["id"] / "stderr.bin").read_bytes()
                if any(line.startswith(b"sandbox-exec:") for line in stderr.splitlines()):
                    report["stopped_reason"] = "sandbox_rejected; coordinator review required"
                    break
    except BaseException as error:
        report["stopped_reason"] = type(error).__name__
    finally:
        report["elapsed_seconds"] = time.monotonic() - started
        report["capture_complete"] = len(report["cases"]) == len(cases) and all(
            case["harness_failure"] is None for case in report["cases"])
        report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        # Exclusive creation, private permissions, no overwrite/adoption of data.
        with output.open("x", encoding="utf-8") as destination:
            json.dump(report, destination, ensure_ascii=True, indent=2, allow_nan=False)
            destination.write("\n")
    print(json.dumps({"report": str(output), "captured": len(report["cases"]),
                      "selected": len(cases), "capture_complete": report["capture_complete"],
                      "oracle_basis": "installed-baseline"}))
    return 0 if report["capture_complete"] else 2


if __name__ == "__main__":
    raise SystemExit(main())
