# Local IDE debug workers

The verified IDE package supports root-authorized local launch profiles for Delve and LLVM `lldb-dap`. The Rust host selects a profile after its ordinary IDE access checks, project and runtime resolution, and checks the package’s executable digest. Selection precedes any worker launch. A failed candidate start is reported to the IDE session through the existing DAP error path.

- Delve uses the resolved absolute `dlv` executable with `dap --listen=127.0.0.1:0`. The Go worker starts it in the existing host-owned process group, recognizes its loopback listener announcement, and relays the original DAP byte stream. Its private startup reply reports readiness and the adapter PID for resource accounting. Categorized stdout and stderr diagnostics use a separate pipe.
- LLVM `lldb-dap` uses the exact built-in stdio profile. The Go launcher replaces itself with the selected adapter on Unix, retaining its PID, process group, native DAP stream, and exit status.
- The host owns session authorization, debugger discovery, build and attach configuration, breakpoints, protocol commands, event streaming, and teardown. Remote, attach, custom, and other adapter profiles use their existing transports.

## Verification

```sh
OTTO_IDE_TEST_DLV=/absolute/path/to/dlv \
OTTO_IDE_TEST_LLDB_DAP=/absolute/path/to/lldb-dap \
GOTOOLCHAIN=go1.27.4 GOPROXY=off go test -race ./cmd/otto-plugin-ide -run '^TestLocalDAP'
```

The real-adapter fixture runs both transports with each installed adapter. It verifies breakpoints, source lines, scopes, stepping, continuation, termination, and disconnect. The separate cancellation fixture interrupts an owned adapter before it reports readiness and verifies that the process is reaped.

The host test `dap::local_worker::tests::verified_local_debug_sessions_match_bundled_launches_and_stop` exercises the ordinary asynchronous IDE session path. Use a verified package selection and `OTTO_IDE_EXPECT_DAP_WORKER=1` for the candidate, and unset both activation variables for the bundled run. The session phase `plugin.ide.local_dap.start` records the selected worker outcome. The pair exercises stepping, stopping, failed launch, and adapter teardown.

The current macOS arm64 fixture passed in bundled and installed modes for Go with Delve 1.27.2 and for C++, Rust, and Zig 0.14.0 with Xcode LLVM 21 `lldb-dap`. The failed-executable check used the actual Delve adapter. The paired host tests observed the worker startup span only in installed mode and checked that owned adapter PIDs disappeared after Stop. The package used worker SHA-256 `036243ac7603a255425b4eea29627d708ed6bcd8cb6eadd7fc5628b2338a9b85` and local archive SHA-256 `73f1de0eeb057bfaa27b5b6dc9a1bd5cab9ad6003df42405712d38b7cc65623e`.
