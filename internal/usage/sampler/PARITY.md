# Usage sampler evidence

Source: otto-usage/src/metrics.rs at pinned revision1f2ef5417569cd885d4768c34f10deca770c4b6d; native formulas follow the pinned sysinfo0.39.6 Apple backend in Cargo.lock. The implementation uses raw Mach/sysctl/libproc counters, not a replacement library's high-level percentages. The latest stable official Go-proxy gopsutil metadata was checked: v4.26.9,2026-09-27,81236e0193191e972dfdf1e15cc1ae53764dc1e0. Its Darwin high-level memory formula differs, so no new dependency was added.

The sampler takes two CPU refreshes separated by200ms, honors the minimum refresh cache, computes per-core/global CPU with source float32 operations, and retains process baselines between samples. Memory uses saturating internal-minus-purgeable plus wired/compressed page counts. Process interval comes from host tick deltas, clock ticks and Mach timebase, with the source200ms floor and backup absolute-time path when clock initialization fails. Initial process CPU and zero-delta retention follow source state. Host/process memory remain actual local counters. No fixed or fabricated samples are supplied to the engine.

The Darwin adapter releases each host port and kernel CPU array; copied Go counters outlive those native allocations. Non-Darwin/non-Cgo and usage_sampler_fixture builds return an explicit unavailable constructor error. Fixture builds inject readers and do not call a native collector. The parent usage wrapper converts every metric field without narrowing; MetricsInterval returns exact u64 seconds.

Observed tests-first undefined sampler API RED: /tmp/otto-usage-sampler-red.log. Initial pure race PASS1.236s. The additional minimum-refresh fixture first failed for missing clock seam (/tmp/otto-usage-sampler-rate-red.log), then full pure race PASS1.224s after preserving the source refresh interval. Worker final adapter fixture gate also PASS1.224s. Signed wrapped Mach CPU words retain source signed arithmetic; tests do not silently clamp them into a different formula.

Coordinator actual Darwin probe: OTTO_USAGE_TEST_NATIVE_SAMPLER=1 GOMAXPROCS=2 dev/go test -p2 -race ./internal/usage/sampler -run '^TestCoordinatorActualDarwinSampler$' -count1 -v passed test0.40s/package1.633s, exit0. No C header/type repair was needed. It actually constructs the adapter and samples current-process/host counters twice, checks finite values, real positive total memory/RSS, active-session propagation and a real hostname. This is an actual local probe, not a whole-app performance measurement, exact live cross-language numeric comparison or proof of every kernel failure/hotplug path.

## Readonly per-PID resource extension (code-only checkpoint)

Coordinator approved this narrow extension after usage-owner API freeze. Root
captured actual missing-API RED in reports/local/usage-process-resources-red.log.
New ProcessResources returns raw existing Process/Clock DTOs and ClockValid,
observed time and owned-copy native identity; it performs no CPU normalization,
cohort selection, readiness inference, argv read or process signal. Snapshot and
ResourceCoalition check exact PID/birth/real UID/executable/zombie before and after
raw reads. Vanished/changed is absent; clock failure does not fabricate zero RSS.
Canceled operations avoid native reads. Coalition requires source flavor20,
exact40-byte native payload and nonzero index0.

The existing Darwin C task extraction was factored into explicit-PID helper;
legacy getpid wrapper retains its previous result handling and own-PID Reader,
Sample/formulas are unchanged. Existing Reader interface was not extended and no
blocking Sample/200ms sleep is called for a cohort. Injected resources_test.go
covers unit preservation and identity/error/absence boundaries. Public
NewProcessResources takes a real processidentity.Inspector; injected seams remain
private. Unsupported platform/cgo modes explicitly error rather than synthesize.
Linux per-PID resources are not claimed by this Darwin extension.

This is formatted source only. Author ran no Go compiler/test/native sampler or
engine. Root owns bounded injected-CGO verification and all actual native gates;
no GREEN or native measurement is claimed here. Telemetry source sampler state,
Wails cohort policy/embedding attribution, Trace/Profile and full25 gate remain
separate pending stages.

Coordinator subsequently reported injected ProcessResources race gate PASS1.229s
and tagged telemetry fixture compile PASS. This verifies the private raw-reader
boundaries; actual per-PID/coalition resource measurement remains a distinct
coordinator gate. Existing actual own-PID Sampler evidence above is not relabeled
as proof of this new identity-checked API.
