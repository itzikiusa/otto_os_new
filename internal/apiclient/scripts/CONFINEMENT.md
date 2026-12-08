# Darwin launch contract: code implemented, execution gates pending

Root approved this host-launch design and its code-only implementation.
NewConfined now constructs it, but no sandbox/VM/native capability probe has
been executed by this worker.
The code-only Rust candidate preserves source Context::default, including its
possible CWD-rooted SimpleModuleLoader; it registers no additional host APIs and
does not run promise jobs. Those facts alone do not certify capability isolation.
Use NewConfined/ConfinedRunner for production composition; unconfined New
is explicitly synthetic-peer-only and is not an acceptable production default.

The trusted composition selects DarwinSeatbelt for the actual script Runner.
Job JSON never selects executable, launcher, argv, policy, directories or grants.
The host resolves the owned signed/distributed absolute helper path once and
rejects missing/nonregular/symlink-switched deployment artifacts according to the
coordinator's packaging ownership check. It allocates each job's mode0700 CWD;
the helper and every component of its deployment path must be outside that CWD
and not writable by the job. Keep the existing daemon-wide admission/deadline.

Inside Run, after private CWD allocation but before Start, build an argv vector:

```
/usr/bin/sandbox-exec -p <generated-policy> <absolute-owned-helper> apiclient-script
```

Use exec.Command directly, no shell, no PATH lookup, no environment (including
HOME/TMPDIR), no ExtraFiles and stderr=/dev/null, preserving source env_clear.
stdin/out and the process group remain owned by the Go supervisor. sandbox-exec
execs the helper in that same PID/group; the nonreaping exit observer and sole
Wait owner retain their existing lifecycle. Profile rejection/helper launch
failure is an actual source-style process failure, never a second unconfined
attempt. Unsupported OS/absent launcher is a host configuration error before
admission, not successful script execution. Root must review the exact resulting
errors. Synthetic-only unconfined private-peer tests remain explicitly separate
from the actual configured runtime; the API cannot toggle this host choice.

Policy source is the coordinator-executed oracle's narrow sandbox_profile, with
the installed Otto app/framework grants removed. Substitute only two separately
validated/quoted absolute host paths, HELPER and JOB. Reject ASCII controls;
escape backslash and quote in SBPL string literals (no concatenated Scheme from
job text). No import of system.sb, user policy or application-framework scopes:

```scheme
(version 1)
(deny default)
(allow process-exec (literal "HELPER"))
(allow signal (target self))
(allow sysctl-read)
(allow file-read-metadata)
(allow file-read* file-test-existence (literal "/"))
(allow file-read*
  (subpath "/System/Library")
  (subpath "/usr/lib")
  (subpath "/System/Volumes/Preboot/Cryptexes/OS/System/Library")
  (subpath "/System/Volumes/Preboot/Cryptexes/OS/usr/lib")
  (subpath "/Library/Apple/System/Library")
  (literal "HELPER") (subpath "JOB")
  (literal "/dev/null") (literal "/dev/urandom") (literal "/dev/random"))
(allow file-map-executable
  (subpath "/System/Library")
  (subpath "/usr/lib")
  (subpath "/System/Volumes/Preboot/Cryptexes/OS/System/Library")
  (subpath "/System/Volumes/Preboot/Cryptexes/OS/usr/lib")
  (subpath "/Library/Apple/System/Library")
  (literal "HELPER"))
(allow file-write* (subpath "JOB"))
(allow file-write-data (literal "/dev/null"))
(deny file-map-executable (subpath "JOB"))
(deny network*)
```

Global metadata traversal is retained from the proven oracle profile; it grants
metadata, not file contents, and must be listed honestly in capability results.
The literal-root rule supports dyld's root openat anchor; it grants no descendant
contents. JOB is readable/writable and now has an explicit executable-map deny. Root
proved the prior absence of an explicit map grant was insufficient: a valid
registered signed copy mapped successfully there. The exact overlapping grant
responsible has not been isolated; the new deny is narrowly job-scoped. No process-
fork, Mach-service lookup, external contents/Keychain/profile/state, network or
other executable grant is present. This does not use TCC entitlements or copy
any user browser/daemon profile. Root must inspect/sign the distributable binary
and its actual library load commands before accepting these exact OS scopes;
a missing dependency is a failed confined pilot, never authorization to broaden
policy. The current source oracle's installed-app frameworks are not presumed
necessary for the standalone helper.

Implemented code-first host regressions cover argv/injection
rejection, exact generated policy/hash, empty environment, source child literal,
no unsandboxed fallback, private scratch validation and no executable scratch
scope. Artifact removal after construction fails before queued admission; command
building rechecks identity/size/mtime/mode before Start. These are deployment
consistency checks, not cryptographic signing or a proof against a malicious
concurrent host mutating its own deployment directory. Root owns packaging/path
ownership/signature verification. Coordinator alone executes the reviewed native
launch/capability gates:

1. Run a harmless owned native probe under the exact same launch builder and
   policy (not its own custom permissive profile). It must read/write JOB and
   fail opening an owned sentinel outside JOB. Test source module import from
   JOB versus that outside sentinel separately; deferred promises are not
   mistaken for an executed denied read.
2. Native probes must fail a real connect to an allocated private listener,
   fail fork/exec of a harmless owned probe, fail executable mapping of a file
   created in JOB, and fail Mach lookup of an owned test service if such a
   service fixture is available. Do not test production services/profiles or
   infer OS denial from undefined JS globals. Failure to construct any probe is
   an explicit unverified obligation.
3. Real candidate53 full-outcome capture through this exact launch contract,
   retaining every source difference (JSON diagnostics/order/coercion included).
   Keep separate supplemental dynamic-import/Function/async/host-API cases;
   never replace the frozen53 or silently alter source loader semantics.
4. Nine process obligations in CANDIDATE.md: actual early limits/refusals,
   one bounded memory watchdog job, wall timeout/abort/output cap, four slots,
   bad protocol, env/descriptors and mixed live SQL/regex survival. A real OOM
   probe needs parent RSS sampling plus an independent bounded kill, so an
   unexpectedly ineffective child watchdog cannot exhaust host memory.
5. Measure launcher+fresh VM latency and resources, one/four-job peaks and
   post-reap memory. Capture exact OS/helper/policy/build hashes and refused
   RLIMIT calls outside protocol stdout. No stdout fields/error rewriting or
   relaxed sandbox grants are authorized by this proposal.

The Rust source resource hook moved from source pre_exec to the earliest helper
branch. This preserves its numeric/best-effort syscall policy but is a deliberate
placement change: the dynamic loader runs first. Kernel probe/actual resource
measurements must include that startup window. The parent still kills/reaps
within ten seconds; source watchdog starts before reading stdin in child_main.
The launcher code is implemented, but no actual candidate execution, sandbox
acceptance or capability success is claimed by this document.
