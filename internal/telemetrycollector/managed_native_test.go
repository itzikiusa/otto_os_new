//go:build (darwin || linux) && cgo && otto_telemetry_native

package telemetrycollector

// Coordinator-only gates. This file compiles a private C fixture and deliberately
// kills its own fixture parent to reproduce genuine orphan adoption. It performs
// no collector download, OTEL execution, real profile access or ClickHouse I/O.
import (
	"context"
	"os"
	"os/exec"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type nativeCollectorFixture struct {
	root, dir, config, exe string
	runtime                *ManagedRuntime
	children               []*exec.Cmd
	orphans                []candidate
	ids                    []managedIdentity
}

func newNativeCollectorFixture(t *testing.T, version string) *nativeCollectorFixture {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "telemetry")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "fixture.c")
	const program = `
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
int main(int argc,char **argv){
 const char *file=getenv("OTTO_RECOVERY_FIXTURE_PARENT");
 if(file){unsetenv("OTTO_RECOVERY_FIXTURE_PARENT");pid_t pid=fork();if(pid<0)return 2;if(pid==0){execv(argv[0],argv);_exit(3);}FILE *out=fopen(file,"w");if(!out)return 4;fprintf(out,"%d",pid);fclose(out);}
 for(;;)pause();
}
`
	if err := os.WriteFile(source, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	selectedDir := filepath.Join(dir, "collector-"+collectorVersion)
	if err := os.MkdirAll(selectedDir, 0700); err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(selectedDir, "otelcol-contrib")
	if output, err := exec.Command("cc", source, "-o", selected).CombinedOutput(); err != nil {
		t.Fatalf("compile isolated process fixture: %v: %s", err, output)
	}
	// Both exact allowlisted locations are fixture-owned and pre-stamped. Even a
	// failing ownership test cannot accidentally fall through to a network install.
	bytes, err := os.ReadFile(selected)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"0.162.0", collectorVersion} {
		binDir := filepath.Join(dir, "collector-"+v)
		if err := os.MkdirAll(binDir, 0700); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(binDir, "otelcol-contrib")
		if err := os.WriteFile(bin, bytes, 0755); err != nil {
			t.Fatal(err)
		}
		digest, err := hashFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "binary.sha256"), []byte(digest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(dir, "collector.json")
	if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewManagedRuntime(nil)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := r.identity(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &nativeCollectorFixture{root: root, dir: dir, config: config, exe: filepath.Join(dir, "collector-"+version, "otelcol-contrib"), runtime: r, ids: ids}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			t.Error(err)
		}
		for _, cmd := range f.children {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		for _, c := range f.orphans {
			kill := syscallKill()
			_, _ = revalidateAndSignal(context.Background(), r.reader, c, &kill)
		}
		// A fixture failure before its pidfile was observed can still leave a
		// private orphan. Reconcile only this exact temporary executable/config
		// identity, never a process name or an unverified PID.
		lock, lockErr := acquireOwnerLock(f.dir)
		if lockErr == nil {
			if err := recoverCandidates(context.Background(), r.reader, f.ids); err != nil {
				t.Error(err)
			}
			lock.Close()
		} else {
			t.Error(lockErr)
		}
	})
	return f
}
func (f *nativeCollectorFixture) spawn(t *testing.T, config string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(f.exe, "--config", config)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f.children = append(f.children, cmd)
	return cmd
}
func (f *nativeCollectorFixture) orphan(t *testing.T) candidate {
	t.Helper()
	file := filepath.Join(f.root, "child.pid")
	cmd := exec.Command(f.exe, "--config", f.config)
	cmd.Env = append(os.Environ(), "OTTO_RECOVERY_FIXTURE_PARENT="+file)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f.children = append(f.children, cmd)
	deadline := time.Now().Add(5 * time.Second)
	var pid processidentity.PID
	for {
		raw, err := os.ReadFile(file)
		if err == nil {
			n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
			if err == nil {
				pid = processidentity.PID(n)
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture child not launched")
		}
		time.Sleep(20 * time.Millisecond)
	}
	basic, err := f.runtime.reader.InspectBasic(context.Background(), pid)
	if err != nil || basic == nil {
		t.Fatal(basic, err)
	}
	var id *managedIdentity
	for i := range f.ids {
		exe, _ := filepath.EvalSymlinks(f.exe)
		if f.ids[i].executable == exe {
			id = &f.ids[i]
			break
		}
	}
	if id == nil {
		t.Fatal("fixture managed identity missing")
	}
	c := candidate{pid: pid, birth: basic.Birth, identity: *id}
	f.orphans = append(f.orphans, c)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	deadline = time.Now().Add(5 * time.Second)
	for {
		b, err := f.runtime.reader.InspectBasic(context.Background(), pid)
		if err == nil && b != nil && b.Birth == c.birth && b.PPID == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture child was not orphaned")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return c
}
func (f *nativeCollectorFixture) alive(t *testing.T, pid processidentity.PID) bool {
	t.Helper()
	b, err := f.runtime.reader.InspectBasic(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	return b != nil && !b.Zombie
}
func TestSourceNativeDisabledRecoveryPreservesDecoy(t *testing.T) {
	for _, v := range []string{"0.162.0", collectorVersion} {
		t.Run(v, func(t *testing.T) {
			f := newNativeCollectorFixture(t, v)
			decoyPath := filepath.Join(f.dir, "another-collector.json")
			os.WriteFile(decoyPath, []byte("{}"), 0600)
			decoy := f.spawn(t, decoyPath)
			orphan := f.orphan(t)
			if err := f.runtime.RecoverOwned(context.Background(), f.dir); err != nil {
				t.Fatal(err)
			}
			// The disabled source startup's recovery component is exercised here. Full
			// service startup binding remains pending its separate composition gate.
			config := telemetry.DefaultConfig()
			if config.Enabled {
				t.Fatal("fixture must remain disabled")
			}
			if f.runtime.Registration().Snapshot() != nil {
				t.Fatal("recovery fabricated collector readiness/registration")
			}
			if alive, err := revalidateAndSignal(context.Background(), f.runtime.reader, orphan, nil); err != nil || alive {
				t.Fatal("orphan survived disabled recovery", alive, err)
			}
			if !f.alive(t, processidentity.PID(decoy.Process.Pid)) {
				t.Fatal("different config process terminated")
			}
			raw, _ := os.ReadFile(f.config)
			if string(raw) != "{}" {
				t.Fatal("disabled recovery rewrote config")
			}
		})
	}
}
func TestSourceNativeLiveOwnerBlocksBeforeConfigRewrite(t *testing.T) {
	for _, v := range []string{"0.162.0", collectorVersion} {
		t.Run(v, func(t *testing.T) {
			f := newNativeCollectorFixture(t, v)
			cmd := f.spawn(t, f.config)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			collector, err := f.runtime.StartManaged(ctx, f.dir, "http://127.0.0.1:1", telemetry.DefaultConfig(), true)
			if collector != nil {
				collector.Stop(context.Background())
			}
			if err == nil || !strings.Contains(err.Error(), "live owner") {
				t.Fatal(err)
			}
			raw, _ := os.ReadFile(f.config)
			if string(raw) != "{}" {
				t.Fatal("live owner config rewritten")
			}
			if !f.alive(t, processidentity.PID(cmd.Process.Pid)) {
				t.Fatal("live owner terminated")
			}
		})
	}
}
func TestSourceNativeChangedBirthIsNeverSignaled(t *testing.T) {
	f := newNativeCollectorFixture(t, "0.162.0")
	c := f.orphan(t)
	stale := c
	stale.birth.Fraction++
	kill := syscallKill()
	if alive, err := revalidateAndSignal(context.Background(), f.runtime.reader, stale, &kill); alive || err != nil {
		t.Fatal(alive, err)
	}
	if alive, err := revalidateAndSignal(context.Background(), f.runtime.reader, c, nil); err != nil || !alive {
		t.Fatal("stale birth killed current process", alive, err)
	}
	if err := f.runtime.RecoverOwned(context.Background(), f.dir); err != nil {
		t.Fatal(err)
	}
}
func TestSourceNativeRelativeDirectoryStartupCancellation(t *testing.T) {
	f := newNativeCollectorFixture(t, collectorVersion)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(relative) {
		t.Fatal("not relative")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		c, err := f.runtime.StartManaged(ctx, relative, "http://127.0.0.1:1", telemetry.DefaultConfig(), true)
		if c != nil {
			_ = c.Stop(context.Background())
		}
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	var actual *OwnedChildIdentity
	for {
		actual = f.runtime.Registration().Snapshot()
		if actual != nil {
			args, err := f.runtime.reader.Arguments(context.Background(), actual.PID, actual.Birth)
			if err == nil && len(args) == 3 && filepath.IsAbs(args[2]) {
				break
			}
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("relative setting did not launch recoverable absolute config")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if actual == nil {
		t.Fatal("startup identity missing before readiness")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("fixture has no health endpoint, cannot be ready")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled startup child cleanup exceeded deadline")
	}
	if f.runtime.Registration().Snapshot() != nil {
		t.Fatal("canceled startup retained identity")
	}
	all, err := snapshotManaged(context.Background(), f.runtime.reader, f.ids)
	if err != nil || len(all) != 0 {
		t.Fatal("canceled startup left child", all, err)
	}
}

func syscallKill() syscall.Signal { return syscall.SIGKILL }
