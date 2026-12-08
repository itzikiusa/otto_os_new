//go:build darwin && cgo && !otto_no_fsevents

package gitservice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// This is opt-in acceptance work: ordinary verification never creates110k files.
// The owned fixture has one commit; setup/cleanup and Go compilation are excluded
// from operation timing. No global filesystem cache is flushed.
func TestNativeLargeTreeAcceptance(t *testing.T) {
	if os.Getenv("OTTO_GIT_LARGE_TREE_ACCEPTANCE") != "1" {
		t.Skip("set OTTO_GIT_LARGE_TREE_ACCEPTANCE=1 for owned100k-tree acceptance")
	}
	t.Setenv("OTTO_GIT_FSMONITOR", "")
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	setup := time.Now()
	fixtureGit(t, root, "init", "-b", "main")
	fixtureGit(t, root, "config", "user.name", "Private fixture")
	fixtureGit(t, root, "config", "user.email", "fixture@example.invalid")
	fixtureGit(t, root, "config", "gc.auto", "0")
	for directory := 0; directory < 100; directory++ {
		name := filepath.Join(root, fmt.Sprintf("d%03d", directory))
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		for file := 0; file < 1000; file++ {
			if err := os.WriteFile(filepath.Join(name, fmt.Sprintf("f%04d.txt", file)), []byte("x\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("target/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "add", "--", ".")
	fixtureGit(t, root, "commit", "-m", "one private benchmark snapshot")
	if err := os.Mkdir(filepath.Join(root, "untracked"), 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10000; i++ {
		if err := os.WriteFile(filepath.Join(root, "untracked", fmt.Sprintf("u%05d.txt", i)), []byte("u\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	setupTime := time.Since(setup)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(parent, "spawns")
	shim := filepath.Join(parent, "git-counting-fixture")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\t%%s\\n' \"$$\" \"$*\" >> %q\nexec %q \"$@\"\n", counter, real)
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer git.Close()
	var lastStatus atomic.Int64
	report := largeTreeReport{Schema: 1, GoVersion: runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, GOMAXPROCS: runtime.GOMAXPROCS(0), TrackedFiles: 100001, UntrackedFiles: 10000, HistoryCommits: 1, SetupMS: milliseconds(setupTime), MemoryAfterSetup: heapSnapshot(), Phases: []largeTreePhase{}, Notes: []string{
		"LocalGit and one real recursive FSEvents stream in a private temporary repository; not the daemon, UI, whole app, parallel sessions or external forges.",
		"First status is a new-service/request-cold read, not an OS-cold read: fixture creation/add/commit warm the filesystem; no shared cache flush.",
		"Setup/compilation/cleanup are excluded from operation timing. Source status assertion:100k tracked plus10k untracked,5000 untracked rows and exact total;3s default status budget.",
		"RSS is sampled every100ms via ps and can miss short-lived peaks; child CPU uses getrusage minus measured ps observer child CPU; self CPU includes Go observer parsing unless phase says observer disabled.",
		"Darwin maxrss is a process lifetime high-water including setup, not simultaneous tree RSS. Child maxrss is maximum one reaped child and can include setup Git; it is not a sum.",
		"Idle CPU has no sampling subprocess or memory sampler inside its2s window; before/after RSS snapshots are outside the CPU window.100% CPU means one core.",
		"Shared operating-system FSEvents service/kernel CPU and memory are not attributed to this owned process tree. No whole-app resource pass is inferred.",
	}}
	status := func(name string) RepoStatus {
		var result RepoStatus
		phase, err := measureLargeTreePhase(name, true, func() error {
			started := time.Now()
			value, err := git.Status(context.Background())
			lastStatus.Store(int64(time.Since(started)))
			result = value
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		phase.GitSpawns = takeLargeTreeSpawns(t, counter)
		if len(phase.GitSpawns) != 1 || !strings.HasPrefix(phase.GitSpawns[0], "status ") {
			t.Fatalf("status foreground budget %v", phase.GitSpawns)
		}
		if !result.UntrackedTruncated || result.UntrackedTotal == nil || *result.UntrackedTotal != 10000 {
			t.Fatalf("source untracked accounting %+v", result)
		}
		report.Phases = append(report.Phases, phase)
		return result
	}
	first := status("first_service_status")
	if len(first.Changes) != UntrackedRowCap {
		t.Fatalf("source row cap %d", len(first.Changes))
	}
	warm := status("warm_status")
	if len(warm.Changes) != UntrackedRowCap {
		t.Fatal("warm source row cap")
	}
	budget := 3 * time.Second
	if raw := os.Getenv("OTTO_STATUS_BUDGET_MS"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		budget = time.Duration(value) * time.Millisecond
	}
	if lastStatus.Load() >= int64(budget) {
		t.Errorf("warm source status budget: %v >= %v", time.Duration(lastStatus.Load()), budget)
	}
	changes := make(chan observedWatchChange, 64)
	watchers := NewRepoWatchers(context.Background(), WatchOptions{LastStatus: func(string) time.Duration { return time.Duration(lastStatus.Load()) }, Emit: func(change WatchChange) { changes <- observedWatchChange{change, time.Now()} }})
	defer watchers.Close()
	phase, err := measureLargeTreePhase("arm_recursive_fsevents", true, func() error {
		return watchers.Touch("private-large-repo", "private-workspace", root, git.GitDirectory())
	})
	if err != nil {
		t.Fatal(err)
	}
	report.Phases = append(report.Phases, phase)
	// Let any registration events settle before the defined quiet CPU window.
	time.Sleep(500 * time.Millisecond)
	for len(changes) > 0 {
		<-changes
	}
	report.IdleRSSBefore, _, err = sampleOwnedRSS()
	if err != nil {
		t.Fatal(err)
	}
	idle, err := measureLargeTreePhase("watcher_idle_cpu_2s_no_sampler", false, func() error { time.Sleep(2 * time.Second); return nil })
	if err != nil {
		t.Fatal(err)
	}
	report.Phases = append(report.Phases, idle)
	report.IdleRSSAfter, _, err = sampleOwnedRSS()
	if err != nil {
		t.Fatal(err)
	}
	relative := "d000/f0000.txt"
	var observed observedWatchChange
	editAt := time.Now()
	phase, err = measureLargeTreePhase("single_edit_to_native_event", true, func() error {
		editAt = time.Now()
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(relative)), []byte("edited\n"), 0600); err != nil {
			return err
		}
		select {
		case observed = <-changes:
			return nil
		case <-time.After(6 * time.Second):
			return fmt.Errorf("no source watcher event within adaptive5s ceiling plus delivery allowance")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	report.EditEventLatencyMS = milliseconds(observed.at.Sub(editAt))
	report.EditEventPaths = observed.change.Paths
	if observed.change.Paths != nil {
		found := false
		for _, path := range *observed.change.Paths {
			found = found || path == relative
		}
		if !found {
			t.Fatalf("edit path missing %+v", observed.change)
		}
	}
	report.Phases = append(report.Phases, phase)
	modified := status("single_edit_status")
	found := false
	for _, change := range modified.Changes {
		found = found || change.Path == relative && change.Unstaged
	}
	if !found {
		t.Fatal("edited tracked file missing")
	}
	phase, err = measureLargeTreePhase("ignored_target_churn", true, func() error {
		for i := 0; i < 100; i++ {
			if err := os.WriteFile(filepath.Join(root, "target", fmt.Sprintf("object-%03d", i)), []byte("ignored\n"), 0600); err != nil {
				return err
			}
		}
		wait := max(time.Second, WatchEventGap(time.Duration(lastStatus.Load()))+300*time.Millisecond)
		select {
		case event := <-changes:
			return fmt.Errorf("ignored churn emitted source-noise event %+v", event.change)
		case <-time.After(wait):
			return nil
		}
	})
	if err != nil {
		t.Error(err)
	}
	report.Phases = append(report.Phases, phase)
	watchers.Close()
	git.Close()
	runtime.GC()
	report.MemoryAfterCloseGC = heapSnapshot()
	report.FinalOwnedRSS, _, err = sampleOwnedRSS()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("OTTO_GIT_LARGE_TREE_JSON " + string(raw))
}

type observedWatchChange struct {
	change WatchChange
	at     time.Time
}
type largeTreeHeap struct{ HeapAlloc, HeapInuse, HeapObjects, Sys uint64 }

func heapSnapshot() largeTreeHeap {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return largeTreeHeap{m.HeapAlloc, m.HeapInuse, m.HeapObjects, m.Sys}
}

type ownedRSS struct{ SelfBytes, DescendantBytes, TreeBytes int64 }
type largeTreeReport struct {
	Schema                                                   int
	GoVersion, GOOS, GOARCH                                  string
	GOMAXPROCS, TrackedFiles, UntrackedFiles, HistoryCommits int
	SetupMS                                                  float64
	MemoryAfterSetup, MemoryAfterCloseGC                     largeTreeHeap
	IdleRSSBefore, IdleRSSAfter, FinalOwnedRSS               ownedRSS
	EditEventLatencyMS                                       float64
	EditEventPaths                                           *[]string
	Phases                                                   []largeTreePhase
	Notes                                                    []string
}
type largeTreePhase struct {
	Name                                                                             string
	OperationMS, WindowMS, SelfCPUMS, ChildCPUMS, PSObserverCPUMS, OneCoreCPUPercent float64
	SamplerEnabled                                                                   bool
	RSSPeak                                                                          ownedRSS
	SelfLifetimeMaxRSS, ReapedChildLifetimeMaxRSS                                    int64
	Samples                                                                          int
	GitSpawns                                                                        []string
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}
func oneCorePercent(cpu, wall time.Duration) float64 {
	if wall <= 0 {
		return 0
	}
	return 100 * float64(cpu) / float64(wall)
}
func measuredChildCPU(delta, observer time.Duration) time.Duration { return max(0, delta-observer) }
func usageCPU(usage syscall.Rusage) time.Duration {
	return time.Duration(usage.Utime.Sec+usage.Stime.Sec)*time.Second + time.Duration(usage.Utime.Usec+usage.Stime.Usec)*time.Microsecond
}
func readLargeTreeUsage() (syscall.Rusage, syscall.Rusage, error) {
	var own, children syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &own); err != nil {
		return own, children, err
	}
	err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &children)
	return own, children, err
}
func measureLargeTreePhase(name string, sample bool, operation func() error) (largeTreePhase, error) {
	phase := largeTreePhase{Name: name, SamplerEnabled: sample}
	startSelf, startChildren, err := readLargeTreeUsage()
	if err != nil {
		return phase, err
	}
	window := time.Now()
	var sampler *largeTreeSampler
	if sample {
		sampler = startLargeTreeSampler()
	}
	started := time.Now()
	operationErr := operation()
	phase.OperationMS = milliseconds(time.Since(started))
	if sampler != nil {
		sampler.close()
		phase.RSSPeak = sampler.peak
		phase.Samples = sampler.samples
		phase.PSObserverCPUMS = milliseconds(sampler.cpu)
		if sampler.err != nil {
			return phase, sampler.err
		}
	}
	endSelf, endChildren, err := readLargeTreeUsage()
	if err != nil {
		return phase, err
	}
	wall := time.Since(window)
	phase.WindowMS = milliseconds(wall)
	selfCPU := max(0, usageCPU(endSelf)-usageCPU(startSelf))
	childCPU := max(0, usageCPU(endChildren)-usageCPU(startChildren))
	if sampler != nil {
		childCPU = measuredChildCPU(childCPU, sampler.cpu)
	}
	phase.SelfCPUMS = milliseconds(selfCPU)
	phase.ChildCPUMS = milliseconds(childCPU)
	phase.OneCoreCPUPercent = oneCorePercent(selfCPU+childCPU, wall)
	phase.SelfLifetimeMaxRSS = endSelf.Maxrss
	phase.ReapedChildLifetimeMaxRSS = endChildren.Maxrss
	return phase, operationErr
}

type largeTreeSampler struct {
	stop, done chan struct{}
	once       sync.Once
	peak       ownedRSS
	cpu        time.Duration
	samples    int
	err        error
}

func startLargeTreeSampler() *largeTreeSampler {
	s := &largeTreeSampler{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			rss, cpu, err := sampleOwnedRSS()
			if err != nil {
				s.err = err
				return
			}
			s.cpu += cpu
			s.samples++
			s.peak.SelfBytes = max(s.peak.SelfBytes, rss.SelfBytes)
			s.peak.DescendantBytes = max(s.peak.DescendantBytes, rss.DescendantBytes)
			s.peak.TreeBytes = max(s.peak.TreeBytes, rss.TreeBytes)
			select {
			case <-s.stop:
				return
			case <-ticker.C:
			}
		}
	}()
	return s
}
func (s *largeTreeSampler) close() { s.once.Do(func() { close(s.stop); <-s.done }) }
func sampleOwnedRSS() (ownedRSS, time.Duration, error) {
	command := exec.Command("/bin/ps", "-axo", "pid=,ppid=,rss=")
	out, err := command.Output()
	if err != nil {
		return ownedRSS{}, 0, err
	}
	observer := command.ProcessState.UserTime() + command.ProcessState.SystemTime()
	type row struct {
		pid, parent int
		rss         int64
	}
	rows := []row{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		kb, e3 := strconv.ParseInt(fields[2], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			return ownedRSS{}, observer, fmt.Errorf("malformed ps numeric fields")
		}
		if pid != command.Process.Pid {
			rows = append(rows, row{pid, parent, kb * 1024})
		}
	}
	owned := map[int]bool{os.Getpid(): true}
	for changed := true; changed; {
		changed = false
		for _, r := range rows {
			if owned[r.parent] && !owned[r.pid] {
				owned[r.pid] = true
				changed = true
			}
		}
	}
	rss := ownedRSS{}
	for _, r := range rows {
		if r.pid == os.Getpid() {
			rss.SelfBytes = r.rss
		} else if owned[r.pid] {
			rss.DescendantBytes += r.rss
		}
	}
	rss.TreeBytes = rss.SelfBytes + rss.DescendantBytes
	if rss.SelfBytes <= 0 {
		return rss, observer, fmt.Errorf("ps omitted the owned test process")
	}
	return rss, observer, nil
}
func takeLargeTreeSpawns(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	result := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if _, argv, ok := strings.Cut(line, "\t"); ok {
			result = append(result, argv)
		}
	}
	return result
}
