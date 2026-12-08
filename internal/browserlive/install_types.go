package browserlive

import (
	"os"
	"otto/internal/chronotime"
	"otto/internal/transcript"
	"runtime"
	"strings"
	"time"
)

const InstalledMarker = ".otto-installed"
const ChromeBinaryEnvironment = "OTTO_CHROME_BIN"
const MaxInstallDownloadBytes uint64 = 400 * 1024 * 1024
const InstallProgressEvery = 250 * time.Millisecond

// Pin is the exact archive/executable provenance selected by the host. Compiled
// production pins are supplied separately from the download/extraction engine.
type Pin struct {
	Build                          ChromeBuild
	Platform, Version, URL, SHA256 string
	Size                           uint64
	Exe, Label                     string
}
type BinarySource string

const (
	BinaryManaged     BinarySource = "managed"
	BinaryEnvironment BinarySource = "env"
)

type InstallState string

const (
	InstallDownloading InstallState = "downloading"
	InstallVerifying   InstallState = "verifying"
	InstallExtracting  InstallState = "extracting"
	InstallInstalled   InstallState = "installed"
	InstallFailed      InstallState = "failed"
)

func (s InstallState) Terminal() bool { return s == InstallInstalled || s == InstallFailed }

type InstallJob struct {
	Build         ChromeBuild  `json:"build"`
	Version       string       `json:"version"`
	State         InstallState `json:"state"`
	ReceivedBytes uint64       `json:"received_bytes"`
	TotalBytes    *uint64      `json:"total_bytes"`
	Error         *string      `json:"error"`
	StartedAt     string       `json:"started_at"`
	FinishedAt    *string      `json:"finished_at"`
}

func installTime(t time.Time) string { v, _ := chronotime.FromTime(t); return v.String() }
func NewInstallJob(p Pin, now time.Time) InstallJob {
	n := p.Size
	return InstallJob{Build: p.Build, Version: p.Version, State: InstallDownloading, TotalBytes: &n, StartedAt: installTime(now)}
}
func CurrentPlatform() string {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return "mac-arm64"
	}
	return ""
}
func validSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range []byte(v) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func EffectiveSHA256(p Pin, override string) *string {
	v := p.SHA256
	if !validSHA256(v) {
		v = strings.TrimSpace(override)
		if !validSHA256(v) {
			return nil
		}
	}
	v = strings.ToLower(v)
	return &v
}
func SHA256Environment(build ChromeBuild) string {
	if build == Chrome {
		return "OTTO_CHROME_SHA256_CHROME"
	}
	return "OTTO_CHROME_SHA256_HEADLESS_SHELL"
}
func ChromiumRoot(data string) string { return transcript.JoinPath(data, "browser", "chromium") }
func BuildDirectory(data string, p Pin) string {
	return transcript.JoinPath(ChromiumRoot(data), p.Version, string(p.Build))
}
func ManagedExecutable(data string, p Pin) string {
	return transcript.JoinPath(BuildDirectory(data, p), p.Exe)
}
func ordinaryFile(path string) bool { i, e := os.Stat(path); return e == nil && i.Mode().IsRegular() }
func IsInstalled(data string, p Pin) bool {
	return ordinaryFile(ManagedExecutable(data, p)) && ordinaryFile(transcript.JoinPath(BuildDirectory(data, p), InstalledMarker))
}

// A nonempty explicit override is authoritative even when it is wrong; source
// never silently falls back to a different browser executable.
func ResolveBinaryWith(data string, p Pin, override *string) (*string, BinarySource) {
	if override != nil {
		v := strings.TrimSpace(*override)
		if v != "" {
			if ordinaryFile(v) {
				return &v, BinaryEnvironment
			}
			return nil, ""
		}
	}
	if IsInstalled(data, p) {
		v := ManagedExecutable(data, p)
		return &v, BinaryManaged
	}
	return nil, ""
}
