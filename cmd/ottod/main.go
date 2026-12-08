package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"otto/internal/adoption"
	"otto/internal/config"
	"otto/internal/daemon"
	"otto/internal/daemonpath"
	"otto/internal/desktop/supervisor"
	"otto/internal/pty"
)

func main() {
	// Pure argv validation rejects mixing new headless selectors with a helper
	// entry before that helper acquires stdin; existing helper argv is unchanged.
	remaining, _, _, parseErr := parseHeadlessHolderArgs(os.Args[1:])
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "ottod: %v\n", parseErr)
		os.Exit(2)
	}
	// Source's explicit first argument selects the frozen holder protocol
	// before signals, configuration, logs, profile locks or validation markers.
	if code, handled := dispatchHolder(os.Args[1:]); handled {
		os.Exit(code)
	}
	if code, handled := dispatchMCPServer(os.Args[1:]); handled {
		os.Exit(code)
	}
	if code, handled := dispatchMCPTools(os.Args[1:]); handled {
		os.Exit(code)
	}
	if code, handled := dispatchRoomOCR(os.Args[1:], os.Stdin, os.Stdout); handled {
		os.Exit(code)
	}
	// Install signals before any profile or database mutation.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// The ordinary/headless daemon has no inherited spawn envelope. Frozen
	// helpers, --version and desktop-owned validation stay on their original
	// fast paths; owned boot augments only after its admitted parent callback.
	if len(remaining) == 0 {
		if err := daemonpath.ApplyProcess(ctx); err != nil {
			canceled := ctx.Err() != nil
			stop()
			if canceled {
				os.Exit(0)
			}
			fmt.Fprintln(os.Stderr, "ottod: source PATH bootstrap failed")
			os.Exit(1)
		}
	}
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	remaining, selectedHolder, holderPresent, err := parseHeadlessHolderArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "ottod: %v\n", err)
		return 2
	}
	args, retireSessions := daemonLifetimeArgs(remaining)
	if len(args) == 1 && args[0] == "desktop-owned" {
		return runOwnedDesktopDaemon(ctx, stderr)
	}
	if code, handled := dispatchHolder(args); handled {
		return code
	}
	if code, handled := dispatchRoomOCR(args, os.Stdin, stdout); handled {
		return code
	}
	if len(args) != 0 {
		if len(args) == 1 && args[0] == "--version" {
			fmt.Fprintln(stdout, "ottod rewrite development")
			return 0
		}
		// These names are real subprocess protocols in the source. Never let
		// an unimplemented helper fall through and accidentally boot a daemon.
		switch args[0] {
		case "apiclient-script", "mcp-tools", "mcp-server":
			fmt.Fprintf(stderr, "ottod: helper %q is not implemented in the Go rewrite\n", args[0])
		default:
			fmt.Fprintf(stderr, "ottod: unsupported arguments %q\n", args)
		}
		return 2
	}
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "ottod: resolve MCP helper executable: %v\n", err)
		return 1
	}
	// Capture the existing installed-authority selector once for both conflict
	// admission and desktop preparation; no extra environment discovery occurs.
	peerPath, peerPresent := os.LookupEnv(supervisor.PeerDescriptorEnvironment)
	peerLookup := func(name string) (string, bool) {
		if name == supervisor.PeerDescriptorEnvironment {
			return peerPath, peerPresent
		}
		return "", false
	}
	base := daemon.BootOptions{MCPToolsBinary: executable, StartPlugins: true, SessionHolders: daemon.SessionHoldersForExecutable(executable), RetireSessionsOnClose: retireSessions}
	if holderPresent {
		holders, err := headlessSessionHolders(ctx, executable, selectedHolder, peerPath)
		if err != nil {
			fmt.Fprintf(stderr, "ottod: %v\n", err)
			return 2
		}
		base.SessionHolders = holders
	}
	options, err := desktopPeerBootOptions(ctx, peerLookup, executable, uint32(os.Getuid()), base)
	if err != nil {
		fmt.Fprintf(stderr, "ottod: %v\n", err)
		return 1
	}
	configuration := config.Load()
	options.AdoptionAdmission, err = adoption.AdmitCommittedStartup(ctx, configuration.DataDir, "")
	if err != nil {
		fmt.Fprintf(stderr, "ottod adopted startup: %v\n", err)
		return 1
	}
	s, err := daemon.NewWithOptions(configuration, options)
	if err != nil {
		fmt.Fprintf(stderr, "ottod: %v\n", err)
		return 1
	}
	if err := s.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "ottod: %v\n", err)
		return 1
	}
	return 0
}

func dispatchHolder(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "pty-holder" {
		return 0, false
	}
	return clampHelperExitCode(pty.RunHolderFromStdin()), true
}
func clampHelperExitCode(code int) int {
	if code < 0 {
		return 0
	}
	if code > 255 {
		return 255
	}
	return code
}

// Only the disposable fixture owner's explicit argv selects final retirement.
// Ambient OTTO_E2E does not alter ordinary restart or Wails lifetimes.
func daemonLifetimeArgs(args []string) ([]string, bool) {
	if len(args) == 1 && args[0] == "e2e-disposable" {
		return nil, true
	}
	return args, false
}
