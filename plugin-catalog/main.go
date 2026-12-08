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
	"slices"
	"strings"
	"syscall"
)

const rootEnv = "OTTO_FIRST_PARTY_PLUGIN_DIR"

var plugins = []string{
	"agents", "api", "aws", "browser", "ci", "connectors", "containers",
	"git", "home", "ide", "insights", "kubernetes", "mcp", "personal-agents",
	"product", "rooms", "skills-lab", "threads", "usage", "vault", "workflows",
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "pack" {
		return runPack(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "pack-ui" {
		return runPackUI(ctx, args[1:], out)
	}
	usage := "Usage: otto-plugins install [--root /absolute/path] [--channel stable|rc] [--tag vX.Y.Z] <slug>"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, usage)
		fmt.Fprintln(out, packUsage)
		fmt.Fprintln(out, packUIUsage)
		return nil
	}
	if len(args) == 0 || args[0] != "install" {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprintln(out, usage) }
	root := flags.String("root", os.Getenv(rootEnv), "absolute first-party plugin install directory")
	channel := flags.String("channel", "stable", "stable or rc releases")
	tag := flags.String("tag", "", "exact published release tag")
	prebuilt := flags.Bool("prebuilt-preview", false, "install a prebuilt compatibility preview archive")
	readABI := flags.Bool("host-ui-abi-stdin", false, "validate against the embedded host UI ABI receipt read from stdin")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New(usage)
	}
	slug := flags.Arg(0)
	if !slices.Contains(plugins, slug) {
		return fmt.Errorf("plugin %q is outside the first-party catalog", slug)
	}
	if *channel != "stable" && *channel != "rc" {
		return fmt.Errorf("unknown channel %q (use stable or rc)", *channel)
	}
	if !filepath.IsAbs(*root) {
		return fmt.Errorf("set --root or %s to an absolute install directory", rootEnv)
	}
	if *tag != "" {
		if len(*tag) > 128 || !versionPattern.MatchString(*tag) {
			return fmt.Errorf("invalid release tag %q", *tag)
		}
		tagChannel := "stable"
		if strings.Contains(*tag, "-rc.") {
			tagChannel = "rc"
		}
		channelSet := false
		flags.Visit(func(f *flag.Flag) { channelSet = channelSet || f.Name == "channel" })
		if channelSet && *channel != tagChannel {
			return fmt.Errorf("tag %s belongs to the %s channel", *tag, tagChannel)
		}
		*channel = tagChannel
	}

	opts := installOptions{channel: *channel, tag: *tag, prebuilt: *prebuilt}
	if *readABI {
		abi, err := readHostUIABI(os.Stdin)
		if err != nil {
			return err
		}
		opts.hostUI = abi
	}
	release, err := installPlugin(ctx, filepath.Clean(*root), slug, opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s %s selected at %s\n", slug, release.Version, filepath.Join(*root, slug, "active.json"))
	return nil
}
