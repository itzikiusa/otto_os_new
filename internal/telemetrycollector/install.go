package telemetrycollector

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const collectorVersion = "0.163.2"
const archiveLimit int64 = 400 * 1024 * 1024

type releaseSpec struct{ version, platform, archiveSHA, url string }

func releaseFor(goos, arch string) (releaseSpec, error) {
	platform := goos + "_" + arch
	hashes := map[string]string{"darwin_amd64": "296bcc386250563fa547a287aac67b47bb124656d11d9bf40dbc60a883455e6c", "darwin_arm64": "ae0dff18926bc3f1e3ef4d1633c4ad4326781f302da2ba5be2ce215ba86e4b9e", "linux_amd64": "cc19dd6a1b85ca694ef16655688e597f693d0e24d2baecdd50e2db597819eeff", "linux_arm64": "d239e219cf81993213fda2fd6de7dc1f9229d32698c45d2dd7bec31b69c1c004"}
	hash, ok := hashes[platform]
	if !ok {
		return releaseSpec{}, errors.New("managed collector is unavailable on this platform")
	}
	return releaseSpec{collectorVersion, platform, hash, fmt.Sprintf("https://github.com/open-telemetry/opentelemetry-collector-releases/releases/download/v%s/otelcol-contrib_%s_%s.tar.gz", collectorVersion, collectorVersion, platform)}, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Caller holds the owner lock. All staging belongs to a unique child directory;
// malformed/cancelled input never changes the prior binary/stamp pair.
func installArchive(ctx context.Context, dir string, input io.Reader, expected string) (string, error) {
	stage, err := os.MkdirTemp(dir, ".collector-stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	archive, err := os.OpenFile(filepath.Join(stage, "download.tar.gz"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(contextReader{ctx, input}, archiveLimit+1))
	if closeErr := archive.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if size > archiveLimit {
		return "", errors.New("collector archive exceeds download limit")
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return "", errors.New("collector checksum mismatch; refusing to execute download")
	}
	raw, err := os.Open(filepath.Join(stage, "download.tar.gz"))
	if err != nil {
		return "", err
	}
	defer raw.Close()
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(contextReader{ctx, gz})
	found := false
	stagedBin := filepath.Join(stage, "otelcol-contrib")
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		clean := filepath.ToSlash(filepath.Clean(header.Name))
		if filepath.IsAbs(header.Name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", errors.New("collector archive contains escaping path")
		}
		if header.Name != "otelcol-contrib" {
			continue
		}
		if found || header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return "", errors.New("collector archive must contain exactly one regular executable")
		}
		found = true
		file, err := os.OpenFile(stagedBin, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(file, tr)
		// Creation permissions are masked by the inherited umask. Set the
		// verified executable's exact mode on its retained private-stage file
		// before publication; neither archive paths nor links control this fd.
		if copyErr == nil {
			copyErr = file.Chmod(0755)
		}
		if closeErr := file.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return "", copyErr
		}
	}
	if _, err := io.Copy(io.Discard, contextReader{ctx, gz}); err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("collector archive extraction failed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest, err := hashFile(stagedBin)
	if err != nil {
		return "", err
	}
	stagedStamp := filepath.Join(stage, "binary.sha256")
	if err := os.WriteFile(stagedStamp, []byte(digest), 0600); err != nil {
		return "", err
	}
	if err := publishInstallPair(dir, stage); err != nil {
		return "", err
	}
	return filepath.Join(dir, "otelcol-contrib"), nil
}
func hashFile(path string) (string, error) {
	file, err := openOwnedFile(path, os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func publishInstallPair(dir, stage string) (result error) {
	names := []string{"otelcol-contrib", "binary.sha256"}
	backup, err := os.MkdirTemp(dir, ".collector-backup-")
	if err != nil {
		return err
	}
	moved := []string{}
	published := []string{}
	defer func() {
		if result != nil {
			for _, name := range published {
				_ = os.Remove(filepath.Join(dir, name))
			}
			for _, name := range moved {
				if err := os.Rename(filepath.Join(backup, name), filepath.Join(dir, name)); err != nil {
					result = errors.Join(result, err)
				}
			}
		}
		if result == nil {
			_ = os.RemoveAll(backup)
		} else if entries, err := os.ReadDir(backup); err == nil && len(entries) == 0 {
			_ = os.Remove(backup)
		}
	}()
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("existing collector install file is not regular")
		}
		if err := os.Rename(path, filepath.Join(backup, name)); err != nil {
			return err
		}
		moved = append(moved, name)
	}
	for _, name := range names {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dir, name)); err != nil {
			return err
		}
		published = append(published, name)
	}
	return nil
}

// Production path is fixed to the reviewed release manifest. Tests exercise the
// archive layer directly; no public arbitrary URL/checksum or unverified bypass.
func installManaged(ctx context.Context, dir string) (string, error) {
	release, err := releaseFor(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	installDir, err := managedInstallDirectory(dir, release.version)
	if err != nil {
		return "", err
	}
	bin := filepath.Join(installDir, "otelcol-contrib")
	stamp := filepath.Join(installDir, "binary.sha256")
	if current, err := os.ReadFile(stamp); err == nil {
		key := collectorFileKey(bin)
		if digest, ok := verifiedDigest(key); ok && digest == string(current) {
			return bin, nil
		}
		if digest, err := hashFile(bin); err == nil && digest == string(current) {
			after := collectorFileKey(bin)
			if key != nil && after != nil && *key == *after {
				rememberDigest(key, digest)
			}
			if key == nil || after == nil || *key == *after {
				return bin, nil
			}
			return "", errors.New("collector binary identity changed during verification")
		}
	}
	client := &http.Client{Timeout: 300 * time.Second}
	req, err := http.NewRequestWithContext(ctx, "GET", release.url, nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("collector download status %d", response.StatusCode)
	}
	return installArchive(ctx, installDir, response.Body, release.archiveSHA)
}

func managedInstallDirectory(dir, version string) (string, error) {
	path := filepath.Join(dir, "collector-"+version)
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("managed collector install directory is not owned regular directory")
		}
	} else if os.IsNotExist(err) {
		if err := os.Mkdir(path, 0700); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	if filepath.Dir(resolved) != base {
		return "", errors.New("managed collector install directory escapes telemetry directory")
	}
	return resolved, nil
}
