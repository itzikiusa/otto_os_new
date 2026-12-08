//go:build otto_installed_idle

// Read-only root-run observation helper. It never launches or signals a process.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"otto/internal/idleprobe"
	"otto/internal/processidentity"
	"otto/internal/telemetrycollector"
	"otto/internal/usage/sampler"
	"path/filepath"
	"time"
)

type selector struct {
	PID          processidentity.PID
	Path, SHA256 string
}
type config struct {
	UID             uint32
	Desktop, Daemon selector
	Seconds         int
}

func run() error {
	var cfg config
	dec := json.NewDecoder(io.LimitReader(os.Stdin, 16384))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&cfg); e != nil {
		return e
	}
	if cfg.Seconds < 60 || cfg.Seconds > 75 || cfg.UID != uint32(os.Getuid()) {
		return errors.New("explicit60–75second sameUID measurement required")
	}
	ins, e := processidentity.NewInspector()
	if e != nil {
		return e
	}
	ctx := context.Background()
	roots := []idleprobe.Root{}
	for i, s := range []selector{cfg.Desktop, cfg.Daemon} {
		b, e := ins.InspectBasic(ctx, s.PID)
		if e != nil {
			return e
		}
		if b == nil || b.Executable == nil || b.RealUID == nil || *b.RealUID != cfg.UID || b.Zombie || !filepath.IsAbs(s.Path) || filepath.Clean(s.Path) != s.Path {
			return errors.New("selected live root unavailable")
		}
		actual, e := os.Stat(*b.Executable)
		if e != nil {
			return e
		}
		selected, e := os.Stat(s.Path)
		if e != nil || !os.SameFile(actual, selected) {
			return errors.New("selected root executable mismatch")
		}
		f, e := os.Open(s.Path)
		if e != nil {
			return e
		}
		h := sha256.New()
		_, e = io.Copy(h, f)
		f.Close()
		if e != nil || hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
			return errors.New("selected root artifact mismatch")
		}
		after, e := ins.InspectBasic(ctx, s.PID)
		if e != nil || after == nil || !idleprobe.Same(*b, *after) {
			return processidentity.ErrChanged
		}
		label := "desktop"
		if i == 1 {
			label = "daemon"
		}
		roots = append(roots, idleprobe.Root{Label: label, Identity: *b})
	}
	raw, e := sampler.NewProcessResources(ins)
	if e != nil {
		return e
	}
	p, e := idleprobe.New(ins, raw, nativeExtras{}, roots, telemetrycollector.IdleProbeDesktopLabel)
	if e != nil {
		return e
	}
	observer, e := ins.InspectBasic(ctx, processidentity.PID(os.Getpid()))
	if e != nil || observer == nil {
		return errors.New("observer own identity unavailable")
	}
	enc := json.NewEncoder(os.Stdout)
	start := time.Now()
	for i := 0; i <= cfg.Seconds; i++ {
		if i > 0 {
			time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second)))
		}
		sample, e := p.Sample(ctx, time.Now())
		if e != nil {
			return e
		}
		own, ok, e := raw.Snapshot(ctx, *observer)
		if e != nil || !ok {
			return errors.New("observer own resources unavailable")
		}
		sample.Observer = &own
		if e = enc.Encode(sample); e != nil {
			return e
		}
	}
	return nil
}
func main() {
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "observer accepts only bounded stdin configuration")
		os.Exit(2)
	}
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "idle observation failed:", e)
		os.Exit(1)
	}
}
