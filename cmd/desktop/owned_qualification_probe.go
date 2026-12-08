//go:build darwin && cgo && otto_owned_qualification

package main

import (
	"bytes"
	"errors"
	"os"
	"otto/internal/desktop/app"
	"path/filepath"
	"syscall"
)

func validateOwnedQualification(o developmentOptions) error {
	root := os.Getenv("OTTO_OWNED_QUAL_ROOT")
	if !filepath.IsAbs(root) {
		return errors.New("owned qualification requires explicit private root")
	}
	info, e := os.Lstat(root)
	if e != nil {
		return e
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0700 || owner.Uid != uint32(os.Getuid()) || os.Getenv("HOME") != root+"/home" || os.Getenv("TMPDIR") != root+"/tmp" || o.DataDir != root+"/data" || o.LogDir != root+"/logs" || !filepath.IsAbs(o.DaemonPath) || !filepath.IsAbs(o.SQLWorkerPath) || !filepath.IsAbs(o.UIAssetDir) || o.Port != 0 {
		return errors.New("owned qualification requires exact private profile/environment and captured finished artifacts, allocated port")
	}
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil || canonical != root {
		return errors.New("canonical prepared private qualification root required")
	}
	markerPath := root + "/.owned-qualification-prepared"
	markerInfo, e := os.Lstat(markerPath)
	if e != nil {
		return e
	}
	markerOwner, ok := markerInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("preparation marker owner unavailable")
	}
	marker, e := os.ReadFile(markerPath)
	if e != nil {
		return e
	}
	if e = validatePreparedQualification(root, marker, markerInfo.Mode(), markerOwner.Uid, uint32(os.Getuid())); e != nil {
		return e
	}
	raw, e := os.ReadFile(filepath.Join(o.DataDir, "desktop", "shortcuts.json"))
	if e != nil {
		return e
	}
	if !bytes.Equal(bytes.TrimSpace(raw), []byte(`{"shortcuts":{"snip":"","assistant":"","assistant.voice":""}}`)) {
		return errors.New("owned qualification requires exact private all-disabled native shortcuts")
	}
	// The prepared root is single-use. Claim before any AppKit or child start;
	// failure is preserved rather than reusing an already-booted private profile.
	claim, e := os.OpenFile(root+"/.owned-qualification-launched", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	return claim.Close()
}
func ownedDevelopmentResult(e error) error { return app.OwnedQualificationResult(e) }
