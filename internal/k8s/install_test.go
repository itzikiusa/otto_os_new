package k8s

import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const helloDigest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

func TestInstallerChecksumArchLocatorAndVersionSourceCases(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "kubectl")
	if e := os.WriteFile(file, []byte("hello"), 0600); e != nil {
		t.Fatal(e)
	}
	list := strings.Repeat("0", 64) + "  k9s_Darwin_amd64.tar.gz\n" + helloDigest + "  k9s_Darwin_arm64.tar.gz\n"
	if e := VerifySHA256(file, helloDigest+"\n", nil); e != nil {
		t.Fatal(e)
	}
	if e := VerifySHA256(file, list, ptr("k9s_Darwin_arm64.tar.gz")); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		s    string
		name *string
	}{{list, ptr("k9s_Darwin_amd64.tar.gz")}, {list, ptr("k9s_Linux_arm64.tar.gz")}, {"<html>not found</html>", nil}} {
		if VerifySHA256(file, tc.s, tc.name) == nil {
			t.Fatal(tc)
		}
	}
	if DownloadArch("aarch64") != "arm64" || DownloadArch("arm64") != "arm64" || DownloadArch("x86_64") != "amd64" {
		t.Fatal("arch")
	}
	data, home, path := filepath.Join(root, "data"), filepath.Join(root, "home"), filepath.Join(root, "path")
	locator := ToolLocator{Path: ptr(""), Home: &home, SystemBins: []string{}}
	name := "private-k8s-test-tool"
	if locator.LocateName(name, data) != nil {
		t.Fatal("unexpected tool")
	}
	write := func(dir string) {
		t.Helper()
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(dir, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(filepath.Join(data, "bin"))
	if p := locator.LocateName(name, data); p == nil || *p != filepath.Join(data, "bin", name) {
		t.Fatal(p)
	}
	write(filepath.Join(home, ".local/bin"))
	if p := locator.LocateName(name, data); p == nil || *p != filepath.Join(home, ".local/bin", name) {
		t.Fatal(p)
	}
	write(path)
	locator.Path = &path
	if p := locator.LocateName(name, data); p == nil || *p != filepath.Join(path, name) {
		t.Fatal(p)
	}
	if v := ParseKubectlClientVersion(`{"clientVersion":{"gitVersion":"v1.30.2"}}`); v == nil || *v != "v1.30.2" {
		t.Fatal(v)
	}
	if ParseKubectlClientVersion("garbage") != nil {
		t.Fatal("invalid version")
	}
	for _, raw := range []string{"Version    v0.32.5\nCommit abc\n", "v0.32.5\n"} {
		if v := ParseK9sVersion(raw); v == nil || *v != "v0.32.5" {
			t.Fatal(v)
		}
	}
}
func installerFixture(t *testing.T, executor Executor) (*Installer, *events.Bus) {
	t.Helper()
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	i, e := NewInstaller(InstallerOptions{Executor: executor, Events: bus, Arch: "arm64", Locator: ToolLocator{Path: ptr(""), Home: ptr(t.TempDir()), SystemBins: []string{}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { i.Close(); bus.Close() })
	return i, bus
}
func TestInstallerLogTailStateIdempotenceEventsAndRetry(t *testing.T) {
	i, bus := installerFixture(t, executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		t.Fatal("state test executed command")
		return CLIOutput{}, nil
	}))
	for n := 0; n < 2000; n++ {
		i.appendLog(K9sTool, fmt.Sprintf("line number %d with some padding text", n))
	}
	job := i.Job(K9sTool)
	if len(job.LogTail) > InstallLogTailCap || !strings.HasPrefix(job.LogTail, "line number") || !strings.HasSuffix(job.LogTail, "line number 1999 with some padding text") {
		t.Fatal(job)
	}
	rx := bus.Subscribe()
	defer rx.Close()
	release := make(chan struct{})
	first, e := i.startJob(KubectlTool, func(ctx context.Context) (string, error) {
		select {
		case <-release:
			return "", errors.New("boom")
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	if e != nil || first.State != InstallRunning {
		t.Fatal(first, e)
	}
	second, e := i.startJob(KubectlTool, func(context.Context) (string, error) { t.Fatal("running job restarted"); return "", nil })
	if e != nil || second.StartedAt == nil || *second.StartedAt != *first.StartedAt {
		t.Fatal(second, e)
	}
	next := func(state InstallState) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		event, e := rx.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		v, ok := event.(events.K8sInstallUpdated)
		if !ok || v.Tool != "kubectl" || v.State != string(state) {
			t.Fatal(event)
		}
	}
	next(InstallRunning)
	close(release)
	next(InstallFailed)
	job = i.Job(KubectlTool)
	if job.Error == nil || *job.Error != "boom" || job.FinishedAt == nil || !strings.Contains(job.LogTail, "failed: boom") {
		t.Fatal(job)
	}
	third, e := i.startJob(KubectlTool, func(context.Context) (string, error) { return "/private/tool", nil })
	if e != nil || third.State != InstallRunning {
		t.Fatal(third, e)
	}
	next(InstallRunning)
	next(InstallDone)
	if i.Job(KubectlTool).State != InstallDone {
		t.Fatal(i.Job(KubectlTool))
	}
}
func TestInstallerDirectDownloadChecksumAndVerifyWithPrivateExecutor(t *testing.T) {
	for _, tool := range []Tool{KubectlTool, K9sTool} {
		t.Run(string(tool), func(t *testing.T) {
			data := t.TempDir()
			var mu sync.Mutex
			var calls []Invocation
			executor := executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
				mu.Lock()
				calls = append(calls, inv)
				mu.Unlock()
				switch inv.Program {
				case "curl":
					args := inv.Args
					if len(args) > 2 && args[1] == "-o" {
						if e := os.WriteFile(args[2], []byte("hello"), 0600); e != nil {
							t.Fatal(e)
						}
						return CLIOutput{}, nil
					}
					url := args[len(args)-1]
					if strings.HasSuffix(url, "stable.txt") {
						return CLIOutput{Stdout: "v1.30.2\n"}, nil
					}
					if strings.HasSuffix(url, "checksums.sha256") {
						return CLIOutput{Stdout: helloDigest + "  k9s_Darwin_arm64.tar.gz\n"}, nil
					}
					return CLIOutput{Stdout: helloDigest}, nil
				case "tar":
					if e := os.WriteFile(filepath.Join(inv.Args[3], "k9s"), []byte("hello"), 0600); e != nil {
						t.Fatal(e)
					}
					return CLIOutput{}, nil
				default:
					if inv.Program != filepath.Join(data, "bin", string(tool)) {
						t.Fatal("unexpected command", inv)
					}
					if tool == KubectlTool {
						return CLIOutput{Stdout: `{"clientVersion":{"gitVersion":"v1.30.2"}}`}, nil
					}
					return CLIOutput{Stdout: "Version v0.32.5"}, nil
				}
			})
			installer, _ := installerFixture(t, executor)
			path, e := installer.install(context.Background(), tool, data)
			if e != nil || path != filepath.Join(data, "bin", string(tool)) {
				t.Fatal(path, e)
			}
			info, e := os.Stat(path)
			if e != nil || info.Mode().Perm() != 0755 {
				t.Fatal(info, e)
			}
			entries, e := os.ReadDir(filepath.Join(data, "bin"))
			if e != nil || len(entries) != 1 {
				t.Fatal(entries, e)
			}
			if len(calls) < 3 {
				t.Fatal(calls)
			}
		})
	}
}

func TestInstallerChecksumFailureKeepsExistingOwnedBinaryAndCleansScratch(t *testing.T) {
	data := t.TempDir()
	bin := filepath.Join(data, "bin")
	if e := os.Mkdir(bin, 0700); e != nil {
		t.Fatal(e)
	}
	dest := filepath.Join(bin, "kubectl")
	if e := os.WriteFile(dest, []byte("old-private-fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	executor := executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		if inv.Program == dest {
			return CLIOutput{Status: 1}, nil
		}
		if inv.Program != "curl" {
			t.Fatal(inv)
		}
		if len(inv.Args) > 2 && inv.Args[1] == "-o" {
			if e := os.WriteFile(inv.Args[2], []byte("hello"), 0600); e != nil {
				t.Fatal(e)
			}
			return CLIOutput{}, nil
		}
		if strings.HasSuffix(inv.Args[len(inv.Args)-1], "stable.txt") {
			return CLIOutput{Stdout: "v1.30.2"}, nil
		}
		return CLIOutput{Stdout: strings.Repeat("0", 64)}, nil
	})
	installer, _ := installerFixture(t, executor)
	_, e := installer.install(context.Background(), KubectlTool, data)
	if e == nil || !strings.Contains(e.Error(), "sha256 mismatch") {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(dest)
	if e != nil || string(raw) != "old-private-fixture" {
		t.Fatal(string(raw), e)
	}
	entries, e := os.ReadDir(bin)
	if e != nil || len(entries) != 1 {
		t.Fatal(entries, e)
	}
}
func TestInstallerPublicStatusRunnableUnknownVersionAndShutdown(t *testing.T) {
	data := t.TempDir()
	bin := filepath.Join(data, "bin")
	if e := os.Mkdir(bin, 0700); e != nil {
		t.Fatal(e)
	}
	dest := filepath.Join(bin, "kubectl")
	if e := os.WriteFile(dest, nil, 0600); e != nil {
		t.Fatal(e)
	}
	installer, _ := installerFixture(t, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		if inv.Program != dest {
			t.Fatal(inv)
		}
		return CLIOutput{Stdout: "not JSON but runnable"}, nil
	}))
	status := installer.ToolStatus(context.Background(), KubectlTool, data)
	if !status.Installed || status.Version == nil || *status.Version != "unknown" || status.Path == nil || *status.Path != dest {
		t.Fatal(status)
	}
	installer.options.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) { return CLIOutput{Status: 1}, nil })
	status = installer.ToolStatus(context.Background(), KubectlTool, data)
	if status.Installed || status.Version != nil || status.Path == nil {
		t.Fatal(status)
	}
	entered := make(chan struct{})
	left := make(chan struct{})
	if _, e := installer.startJob(KubectlTool, func(ctx context.Context) (string, error) {
		close(entered)
		<-ctx.Done()
		close(left)
		return "", ctx.Err()
	}); e != nil {
		t.Fatal(e)
	}
	<-entered
	installer.Close()
	select {
	case <-left:
	default:
		t.Fatal("Close returned before worker")
	}
	if _, e := installer.Start(KubectlTool, data); e == nil {
		t.Fatal("closed installer admitted work")
	}
	installer.Close()
}
