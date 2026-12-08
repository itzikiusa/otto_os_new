// desktop selects the installed Wails/launchd host for a bundled no-argument
// launch, or the isolated development daemon for explicit development arguments.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"otto/internal/spa"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	mode, args := selectDesktopEntry(os.Args[1:])
	var code int
	if mode == desktopEntryInstalled {
		code = runInstalled(ctx, os.Stdout, os.Stderr)
	} else {
		code = run(ctx, args, os.Stdout, os.Stderr)
	}
	stop()
	os.Exit(code)
}
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	selectedPreparation, preparationRequest, preparationSelectorErr := parseNativePreparationSelector(args)
	if preparationSelectorErr != nil {
		fmt.Fprintln(stderr, "otto-desktop:", preparationSelectorErr)
		return 2
	}
	if selectedPreparation {
		return runNativePreparation(ctx, preparationRequest, stdout, stderr)
	}
	selectedNative, nativeRequest, nativeSelectorErr := parseNativeExportSelector(args)
	if nativeSelectorErr != nil {
		fmt.Fprintln(stderr, "otto-desktop:", nativeSelectorErr)
		return 2
	}
	if selectedNative {
		return runNativeExportChild(ctx, nativeRequest, stdout, stderr)
	}
	flags := flag.NewFlagSet("otto-desktop", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var dataDir, logDir, uiDir, sqlWorker, daemonPath string
	var selectedPreparedDir, selectedPreparedSHA string
	var port uint
	var version bool
	flags.StringVar(&dataDir, "data-dir", "", "explicit isolated development profile directory (required)")
	flags.StringVar(&logDir, "log-dir", "", "daemon log directory (default DATA-DIR/logs)")
	flags.StringVar(&uiDir, "ui-dir", "ui/dist", "built SPA directory containing index.html")
	flags.StringVar(&sqlWorker, "sql-worker", "", "absolute SQL syntax worker executable (default: bundled beside desktop)")
	flags.StringVar(&daemonPath, "daemon", "", "absolute finished Go daemon executable (default: ottod beside desktop)")
	flags.StringVar(&selectedPreparedDir, "selected-prepared-dir", "", "explicit absolute prepared copied-generation directory")
	flags.StringVar(&selectedPreparedSHA, "selected-prepared-sha", "", "exact SHA256 of selected prepared receipt (requires selected-prepared-dir)")
	flags.UintVar(&port, "port", 0, "owned loopback daemon port (0 allocates; selected profiles reuse their pinned port)")
	flags.BoolVar(&version, "version", false, "print development version")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Otto development desktop (owned Go daemon; partial native migration)")
		fmt.Fprintln(flags.Output(), "Usage: otto-desktop --data-dir PATH [--ui-dir PATH] [--port PORT]")
		fmt.Fprintln(flags.Output(), "Prepare copied state: otto-desktop --prepare-native-continuity ABSOLUTE_PRIVATE_JSON")
		fmt.Fprintln(flags.Output(), "  Read an explicit copied-input request and prepare an inactive copied profile.")
		fmt.Fprintln(flags.Output(), "  Preparation does not start the app; use the returned --selected-prepared-dir")
		fmt.Fprintln(flags.Output(), "  and --selected-prepared-sha arguments to activate it explicitly.")
		flags.PrintDefaults()
	}
	// Help goes to stdout, including flag's built-in -h/--help behavior.
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		flags.SetOutput(stdout)
		flags.Usage()
		return 0
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "otto-desktop: unexpected positional arguments")
		return 2
	}
	if err := validateSelectedSelectors(args, selectedPreparedDir, selectedPreparedSHA); err != nil {
		fmt.Fprintln(stderr, "otto-desktop:", err)
		return 2
	}
	if version {
		fmt.Fprintln(stdout, "Otto Wails development (partial native migration)")
		return 0
	}
	if dataDir == "" || port > 65535 {
		fmt.Fprintln(stderr, "otto-desktop: --data-dir is required and --port must be 0..65535")
		return 2
	}
	if daemonPath != "" && !filepath.IsAbs(daemonPath) {
		fmt.Fprintln(stderr, "otto-desktop: --daemon must be an absolute path")
		return 2
	}
	if sqlWorker != "" && !filepath.IsAbs(sqlWorker) {
		fmt.Fprintln(stderr, "otto-desktop: --sql-worker must be an absolute path")
		return 2
	}
	if logDir == "" {
		logDir = filepath.Join(dataDir, "logs")
	}
	assets, err := spa.NewDirectory(uiDir)
	if err != nil {
		fmt.Fprintf(stderr, "otto-desktop: built UI assets: %v\n", err)
		return 1
	}
	defer assets.Close()
	if index, ok := assets.Load("index.html"); !ok || len(index) == 0 {
		fmt.Fprintln(stderr, "otto-desktop: built UI index.html is missing or empty")
		return 1
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "otto-desktop: %v\n", err)
		return 1
	}
	options := developmentOptions{DataDir: dataDir, LogDir: logDir, UIAssetDir: uiDir, SQLWorkerPath: sqlWorker, DaemonPath: daemonPath, Port: uint16(port), SelectedPreparedDir: selectedPreparedDir, SelectedPreparedSHA: selectedPreparedSHA}
	if selectedPreparedDir != "" {
		err = runSelectedDevelopmentShell(ctx, options, assets.Load, stderr)
	} else {
		err = runDevelopmentShell(ctx, options, assets.Load, stderr)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return 0
		}
		fmt.Fprintf(stderr, "otto-desktop: %v\n", err)
		return 1
	}
	return 0
}
