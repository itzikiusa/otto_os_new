package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const packUIUsage = "Usage: otto-plugins pack-ui --ui DIRECTORY --out DIRECTORY <slug>"

func uiAssetName(slug string) string { return "otto-plugin-" + slug + "-ui.tar.gz" }

func runPackUI(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("pack-ui", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprintln(out, packUIUsage) }
	ui := flags.String("ui", "", "compiled UI artifact directory")
	destination := flags.String("out", "", "archive destination directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || !slices.Contains(plugins, flags.Arg(0)) || *ui == "" || *destination == "" {
		return errors.New(packUIUsage)
	}
	if err := os.MkdirAll(*destination, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(*destination, ".pack-ui-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	files, digest, err := stageUI(ctx, stage, *ui, 0, 1)
	if err != nil {
		return err
	}
	slug := flags.Arg(0)
	if err := verifyStagedUI(stage, slug, digest, ""); err != nil {
		return err
	}
	slices.Sort(files)
	archive := filepath.Join(*destination, uiAssetName(slug))
	digest, err = publishArchive(ctx, stage, files, "", archive)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  %s\n", digest, archive)
	return nil
}

func fetchReleaseUI(ctx context.Context, scratch, repo string, release releaseDownload) (string, error) {
	archive := filepath.Join(scratch, "ui.tar.gz")
	if err := download(ctx, archive, repo, release, maxPackageBytes); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(scratch, "ui-")
	if err != nil {
		return "", err
	}
	if err := unpackPackage(dir, archive, ""); err != nil {
		return "", err
	}
	return filepath.Join(dir, "ui"), nil
}
