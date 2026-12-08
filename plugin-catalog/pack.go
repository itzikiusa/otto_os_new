package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const packUsage = "Usage: otto-plugins pack --version vX.Y.Z[-rc.N] --worker PATH --ui DIRECTORY --out DIRECTORY [--connector-modes MODE,MODE] <slug>"

func runPack(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("pack", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprintln(out, packUsage) }
	version := flags.String("version", "", "release version")
	worker := flags.String("worker", "", "Go worker executable")
	ui := flags.String("ui", "", "compiled UI artifact directory")
	destination := flags.String("out", "", "archive destination directory")
	var modes connectorModes
	flags.Func("connector-modes", "comma-separated Connector worker modes", func(value string) error {
		if modes != nil {
			return errors.New("pass --connector-modes once")
		}
		modes = strings.Split(value, ",")
		for i := range modes {
			modes[i] = strings.TrimSpace(modes[i])
		}
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || *worker == "" || *ui == "" || *destination == "" || *version == "" {
		return errors.New(packUsage)
	}
	slug := flags.Arg(0)
	if !slices.Contains(plugins, slug) {
		return fmt.Errorf("plugin %q is outside the first-party catalog", slug)
	}
	if len(*version) > 128 || !versionPattern.MatchString(*version) {
		return fmt.Errorf("invalid release version %q", *version)
	}
	if err := validateConnectorModes(slug, modes); err != nil {
		return err
	}
	slices.Sort(modes)
	archive, digest, err := buildArchive(ctx, slug, *version, *worker, *ui, *destination, modes)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  %s\n", digest, archive)
	return nil
}

func descriptorForPack(slug, version, binary string) packageDescriptor {
	descriptor := packageDescriptor{Schema: 1, Plugin: slug, Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH, HostABI: 1, WorkerProtocol: 1, Tools: packageMCPTools(slug)}
	descriptor.Executable.File = binary
	descriptor.UI.Manifest = uiManifest
	return descriptor
}

func buildArchive(ctx context.Context, slug, version, worker, ui, destination string, modes connectorModes) (string, string, error) {
	stem := "otto-plugin-" + slug + "-" + runtime.GOOS + "-" + runtime.GOARCH
	binary := stem
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		return "", "", err
	}
	stage, err := os.MkdirTemp(destination, ".pack-inputs-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(stage)

	descriptor := descriptorForPack(slug, version, binary)
	descriptor.ConnectorModes = modes
	files, err := stagePackInputs(ctx, stage, worker, ui, descriptor)
	if err != nil {
		return "", "", err
	}
	archive := filepath.Join(destination, stem+".tar.gz")
	digest, err := publishArchive(ctx, stage, files, binary, archive)
	return archive, digest, err
}

func stagePackInputs(ctx context.Context, stage, worker, ui string, d packageDescriptor) ([]string, error) {
	info, err := os.Lstat(worker)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
		return nil, fmt.Errorf("%s must be executable", worker)
	}
	binary := d.Executable.File
	workerPath := filepath.Join(stage, binary)
	d.Executable.SHA256, err = copyPackFile(worker, workerPath, maxBinaryBytes)
	if err != nil {
		return nil, err
	}
	if err := verifyGoPlatform(workerPath); err != nil {
		return nil, err
	}

	files, digest, err := stageUI(ctx, stage, ui, info.Size(), 3)
	if err != nil {
		return nil, err
	}
	d.UI.SHA256 = digest
	if err := verifyDescriptor(d, d.Plugin, d.Version, binary); err != nil {
		return nil, err
	}
	manifest, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, packageManifest), append(manifest, '\n'), 0600); err != nil {
		return nil, err
	}
	if err := verifyStagedUI(stage, d.Plugin, d.UI.SHA256, binary); err != nil {
		return nil, err
	}
	files = append(files, packageManifest, binary)
	slices.Sort(files)
	return files, nil
}

func stageUI(ctx context.Context, stage, ui string, size int64, entries int) ([]string, string, error) {
	if err := requireDirectory(ui); err != nil {
		return nil, "", err
	}
	var files []string
	var manifestDigest string
	err := filepath.WalkDir(ui, func(path string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil || path == ui {
			return err
		}
		entries++
		if entries > maxPackageEntries {
			return errors.New("package has too many input entries")
		}
		rel, err := filepath.Rel(ui, path)
		if err != nil {
			return err
		}
		name := "ui/" + filepath.ToSlash(rel)
		if !safePath(name) {
			return fmt.Errorf("invalid UI path %q", name)
		}
		if item.IsDir() {
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if size > maxExpandedBytes {
			return errors.New("package inputs exceed expanded size limit")
		}
		target := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		digest, err := copyPackFile(path, target, entrySize(name, ""))
		if err != nil {
			return err
		}
		if name == uiManifest {
			manifestDigest = digest
		}
		files = append(files, name)
		return nil
	})
	return files, manifestDigest, err
}

func verifyStagedUI(stage, slug, manifestDigest, binary string) error {
	uiFiles, err := scanPackage(stage, binary)
	if err != nil {
		return err
	}
	return verifyUI(stage, slug, manifestDigest, uiFiles)
}

func verifyGoPlatform(path string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return fmt.Errorf("worker must be a Go executable: %w", err)
	}
	var operatingSystem, architecture string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			operatingSystem = setting.Value
		case "GOARCH":
			architecture = setting.Value
		}
	}
	if operatingSystem != runtime.GOOS || architecture != runtime.GOARCH {
		return fmt.Errorf("Go executable platform %s/%s does not match %s/%s", operatingSystem, architecture, runtime.GOOS, runtime.GOARCH)
	}
	return nil
}

func copyPackFile(path, target string, maxSize int64) (string, error) {
	source, err := openRegular(path, maxSize)
	if err != nil {
		return "", err
	}
	defer source.Close()
	dest, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	count, copyErr := io.Copy(io.MultiWriter(dest, hash), io.LimitReader(source, maxSize+1))
	if err := errors.Join(copyErr, dest.Close()); err != nil {
		return "", err
	}
	if count <= 0 || count > maxSize {
		return "", fmt.Errorf("%s is empty or exceeds %d bytes", path, maxSize)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func publishArchive(ctx context.Context, stage string, files []string, binary, archive string) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(archive), ".pack-archive-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	digest, writeErr := archiveDigest(ctx, stage, files, binary, file)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Link publishes the fully written file without replacing another archive.
	if err := os.Link(file.Name(), archive); err != nil {
		return "", fmt.Errorf("publish archive %s: %w", archive, err)
	}
	return digest, nil
}

func archiveDigest(ctx context.Context, stage string, files []string, binary string, output io.Writer) (string, error) {
	hash := sha256.New()
	compressed := gzip.NewWriter(&archiveLimit{Writer: io.MultiWriter(output, hash), remaining: maxPackageBytes})
	writer := tar.NewWriter(&archiveLimit{Writer: compressed, remaining: maxExpandedBytes})
	writeErr := writePackEntries(ctx, writer, stage, files, binary)
	if err := errors.Join(writeErr, writer.Close(), compressed.Close()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func writePackEntries(ctx context.Context, writer *tar.Writer, stage string, files []string, binary string) error {
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(stage, filepath.FromSlash(name))
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		mode := int64(0600)
		if name == binary {
			mode = 0500
		}
		header := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: info.Size(), Format: tar.FormatPAX}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		if err := errors.Join(copyErr, file.Close()); err != nil {
			return err
		}
	}
	return nil
}

type archiveLimit struct {
	io.Writer
	remaining int64
}

func (w *archiveLimit) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, errors.New("archive exceeds package size limit")
	}
	n, err := w.Writer.Write(data)
	w.remaining -= int64(n)
	return n, err
}
