package aws

import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func originalAWSSleeper(t *testing.T, seconds string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "aws")
	script := fmt.Sprintf("#!/bin/sh\nf=\"%s/live.$$\"\ntouch \"$f\"\nls \"%s\" | grep -c '^live' >> \"%s/peaks\"\nsleep %s\nrm -f \"$f\"\n", dir, dir, dir, seconds)
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return bin, dir
}
func originalAWSPeak(t *testing.T, dir string) int {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join(dir, "peaks"))
	if e != nil {
		t.Fatal(e)
	}
	peak := 0
	for _, line := range strings.Fields(string(raw)) {
		n, e := strconv.Atoi(line)
		if e == nil && n > peak {
			peak = n
		}
	}
	return peak
}

type originalAWSCallResult struct {
	out CLIOutput
	err error
}

func originalAWSRunner() *Runner { return NewRunner([]string{"PATH=/usr/bin:/bin"}) }

// Original source: crates/otto-aws/src/cli.rs::background_lane_leaves_room_for_clicks_and_records_wait; source case SHA256 2b26db6b32718dcd1b279ee299bdfd657fd1be43b0d2fb7527bb35fcc57ee9e6.
func TestOriginalAWSCase020(t *testing.T) {
	r := originalAWSRunner()
	slow, bgDir := originalAWSSleeper(t, "0.6")
	quick, _ := originalAWSSleeper(t, "0")
	var wg sync.WaitGroup
	results := make(chan originalAWSCallResult, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, e := r.RunRaw(WithLane(context.Background(), Background), slow, nil, nil, DefaultTimeout, nil)
			results <- originalAWSCallResult{o, e}
		}()
	}
	time.Sleep(150 * time.Millisecond)
	started := time.Now()
	click, e := r.RunRaw(context.Background(), quick, nil, nil, DefaultTimeout, nil)
	wall := time.Since(started)
	wg.Wait()
	close(results)
	allOK := true
	for x := range results {
		allOK = allOK && x.err == nil && x.out.OK()
	}

	// source-assert: 1
	if !allOK {
		t.Fatal("background probe failure")
	}

	// source-assert: 2
	if e != nil || !click.OK() {
		t.Fatal("interactive click failed")
	}
	peak := originalAWSPeak(t, bgDir)

	// source-assert: 3
	if peak > BackgroundPermits {
		t.Fatal("background cap exceeded")
	}

	// source-assert: 4
	if wall >= 500*time.Millisecond {
		t.Fatal("interactive queued behind background")
	}
	s := r.Stats()

	// source-assert: 5
	if s.Samples <= 0 || s.CallMSP95 < s.CallMSP50 {
		t.Fatal("latency distribution")
	}

	// source-assert: 6
	if s.WaitMSP95 < 300 {
		t.Fatal("second-wave queue wait missing")
	}

	// source-assert: 7
	if s.BackgroundMax != BackgroundPermits {
		t.Fatal("background maximum")
	}

}

// Original source: crates/otto-aws/src/cli.rs::the_timeout_covers_the_queue_wait; source case SHA256 8875273cf4db5710575beea7a97fb07ce7154dc283e86c5083ae92ac1ab96586.
func TestOriginalAWSCase021(t *testing.T) {
	r := originalAWSRunner()
	slow, _ := originalAWSSleeper(t, "1.2")
	var wg sync.WaitGroup
	for i := 0; i < BackgroundPermits; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.RunRaw(WithLane(context.Background(), Background), slow, nil, nil, DefaultTimeout, nil)
		}()
	}
	time.Sleep(150 * time.Millisecond)
	started := time.Now()
	_, e := r.RunRaw(WithLane(context.Background(), Background), slow, nil, nil, 300*time.Millisecond, nil)
	wall := time.Since(started)
	wg.Wait()
	var typed core.Error

	// source-assert: 1
	if !errors.As(e, &typed) || typed.Kind != core.Upstream || !strings.Contains(typed.Detail, "waiting for a free CLI slot") {
		t.Fatal("queue deadline diagnostic")
	}

	// source-assert: 2
	if wall >= 900*time.Millisecond {
		t.Fatal("queue-inclusive deadline")
	}

}

// Original source: crates/otto-aws/src/cli.rs::stream_lane_is_not_counted; source case SHA256 8cf1c159b8334ac6abaa8fe6c876633e60ccbe3004722ca9987f383e91c4a493.
func TestOriginalAWSCase022(t *testing.T) {
	r := originalAWSRunner()
	slow, _ := originalAWSSleeper(t, "0.3")
	before := r.Stats().Running
	done := make(chan originalAWSCallResult, 1)
	go func() {
		o, e := r.RunRaw(WithLane(context.Background(), Stream), slow, nil, nil, DefaultTimeout, nil)
		done <- originalAWSCallResult{o, e}
	}()
	select {
	case <-done:
		t.Fatal("source sleeping child finished before observation")
	case <-time.After(100 * time.Millisecond):
	}

	// source-assert: 1
	if r.Stats().Running != before {
		t.Fatal("stream consumed permit")
	}
	result := <-done

	// source-assert: 2
	if result.err != nil || !result.out.OK() {
		t.Fatal("stream process failed")
	}

	// source-assert: 3
	if CurrentLane(context.Background()) != Interactive {
		t.Fatal("lane scope escaped")
	}

}

// Original source: crates/otto-aws/src/cli.rs::concurrent_children_are_capped_daemon_wide; source case SHA256 7f2ef2bc3207d465e4123cb458faca7d5dc78aef2283832b7767e3b544516476.
func TestOriginalAWSCase024(t *testing.T) {
	r := originalAWSRunner()
	bin, dir := originalAWSSleeper(t, "0.15")
	before := r.Stats().SpawnedTotal
	var wg sync.WaitGroup
	results := make(chan originalAWSCallResult, MaxConcurrentChildren*2)
	for i := 0; i < MaxConcurrentChildren*2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, e := r.RunRaw(context.Background(), bin, nil, nil, DefaultTimeout, nil)
			results <- originalAWSCallResult{o, e}
		}()
	}
	wg.Wait()
	close(results)
	allOK := true
	for x := range results {
		allOK = allOK && x.err == nil && x.out.OK()
	}

	// source-assert: 1
	if !allOK {
		t.Fatal("concurrent child failure")
	}
	peak := originalAWSPeak(t, dir)

	// source-assert: 2
	if peak > MaxConcurrentChildren {
		t.Fatal("child cap exceeded")
	}

	// source-assert: 3
	if r.Stats().SpawnedTotal < before+uint64(MaxConcurrentChildren*2) {
		t.Fatal("spawn count lost")
	}

	// source-assert: 4
	if r.Stats().MaxConcurrent != MaxConcurrentChildren {
		t.Fatal("maximum count")
	}

}
