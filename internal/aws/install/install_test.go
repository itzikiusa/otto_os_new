package install

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func fixture(t *testing.T) Paths {
	t.Helper()
	root := t.TempDir()
	p := Paths{DataDir: filepath.Join(root, "data"), Home: filepath.Join(root, "home"), FixedBins: []string{}, FixedBrews: []string{}}
	bins := filepath.Join(root, "tools")
	for _, d := range []string{p.DataDir, p.Home, bins} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	p.Env = []string{"PATH=" + bins, "HOME=" + p.Home, "TEST_DATA=" + p.DataDir}
	return p
}
func script(t *testing.T, p Paths, name, body string) string {
	t.Helper()
	path := filepath.Join(strings.TrimPrefix(p.Env[0], "PATH="), name)
	if e := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return path
}
func instance(t *testing.T, p Paths, timeout time.Duration) *Installer {
	t.Helper()
	b, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(b.Close)
	i, e := NewInstaller(InstallerOptions{Paths: p, Events: b, StepTimeout: timeout})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = i.Close() })
	return i
}
func finished(t *testing.T, i *Installer) InstallJob {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		j := i.Snapshot()
		if j.State == Done || j.State == Failed {
			return j
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("job did not finish")
	return InstallJob{}
}
func TestSourceDiscoveryAndVersion(t *testing.T) {
	p := fixture(t)
	bin := script(t, p, "aws", "printf 'aws-cli/1.32.0 Python' >&2; exit 7")
	if got := Locate(p); got == nil || *got != bin {
		t.Fatalf("locate %v", got)
	}
	v := Version(context.Background(), bin, p.Env)
	if v == nil || *v != "1.32.0" {
		t.Fatalf("version %v", v)
	}
	p.Env = append(p.Env, "OTTO_AWS_BIN= /missing ")
	if Locate(p) != nil {
		t.Fatal("authoritative bad override fell through")
	}
	if ParseVersion("AWS-cli/no") != nil {
		t.Fatal("case fold")
	}
	if v := ParseVersion("aws-cli/ Python"); v == nil || *v != "" {
		t.Fatal("empty suffix is Some")
	}
	if e := os.Chmod(bin, 0600); e != nil {
		t.Fatal(e)
	}
	p.Env = p.Env[:len(p.Env)-1]
	if Locate(p) == nil || Version(context.Background(), bin, p.Env) != nil {
		t.Fatal("presence and executability conflated")
	}
}
func TestSourceIdleAndLogTail(t *testing.T) {
	i := instance(t, fixture(t), 0)
	b, e := json.Marshal(i.Snapshot())
	if e != nil || string(b) != `{"tool":"aws","state":"idle","log_tail":""}` {
		t.Fatalf("%s %v", b, e)
	}
	for n := 0; n < 200; n++ {
		i.appendLog(strings.Repeat("é", 100))
	}
	j := i.Snapshot()
	if len(j.LogTail) > 4096 || !utf8.ValidString(j.LogTail) || !strings.HasSuffix(j.LogTail, "\n") {
		t.Fatal("tail invalid")
	}
}
func TestBrewFailureNeverFallsBackAndEvents(t *testing.T) {
	p := fixture(t)
	brew := script(t, p, "brew", `[ "$HOMEBREW_NO_AUTO_UPDATE" = 1 ] || exit 8
[ "$NONINTERACTIVE" = 1 ] || exit 9
printf '  out'; printf 'err  \n' >&2; exit 23`)
	script(t, p, "curl", `echo forbidden > "$TEST_DATA/curl-called"`)
	i := instance(t, p, 0)
	sub := i.options.Events.Subscribe()
	defer sub.Close()
	i.Start()
	j := finished(t, i)
	if j.State != Failed || j.Error == nil || *j.Error != brew+" exited with 23" || !strings.Contains(j.LogTail, "  outerr\n") {
		t.Fatalf("%+v", j)
	}
	if _, e := os.Stat(filepath.Join(p.DataDir, "curl-called")); !os.IsNotExist(e) {
		t.Fatal("brew failure fell back")
	}
	for _, state := range []string{"running", "failed"} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		e, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v, ok := e.(events.AwsInstallUpdated)
		if !ok || v.Tool != "aws" || v.State != state {
			t.Fatalf("event %+v", e)
		}
	}
}
func TestPkgRealPrivateCommandsAndPartialWrites(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(map[bool]string{true: "complete", false: "partial"}[complete], func(t *testing.T) {
			p := fixture(t)
			script(t, p, "curl", `[ "$1" = -fsSL ] && [ "$2" = -o ] && [ "$4" = https://awscli.amazonaws.com/AWSCLIV2.pkg ] || exit 4
printf pkg > "$3"`)
			extra := ""
			if complete {
				extra = `printf completer > "$HOME/aws-cli/aws_completer"`
			}
			script(t, p, "installer", `[ "$1" = -pkg ] && [ "$3" = -target ] && [ "$4" = CurrentUserHomeDirectory ] || exit 5
/bin/mkdir -p "$HOME/aws-cli"
printf '#!/bin/sh\nprintf "aws-cli/2.99\\n"\n' > "$HOME/aws-cli/aws"
/bin/chmod 700 "$HOME/aws-cli/aws"
`+extra)
			i := instance(t, p, 0)
			i.Start()
			j := finished(t, i)
			if complete && j.State != Done || !complete && j.State != Failed {
				t.Fatalf("%+v", j)
			}
			link := filepath.Join(p.DataDir, "bin/aws")
			if target, e := os.Readlink(link); e != nil || target != filepath.Join(p.Home, "aws-cli/aws") {
				t.Fatalf("partial symlink %s %v", target, e)
			}
			if _, e := os.Stat(filepath.Join(p.DataDir, "tmp/aws-install/AWSCLIV2.pkg")); !os.IsNotExist(e) {
				t.Fatal("successful pkg step must remove downloaded file")
			}
		})
	}
}
func TestRunningIdempotencyTimeoutAndClose(t *testing.T) {
	p := fixture(t)
	script(t, p, "brew", `exec /bin/sleep 30`)
	i := instance(t, p, 40*time.Millisecond)
	first := i.Start()
	second := i.Start()
	if first.State != Running || second.StartedAt == nil || first.StartedAt.String() != second.StartedAt.String() {
		t.Fatal("not same running job")
	}
	j := finished(t, i)
	if j.Error == nil || !strings.HasSuffix(*j.Error, " timed out") {
		t.Fatalf("%+v", j)
	}
	i = instance(t, p, 0)
	i.Start()
	start := time.Now()
	if e := i.Close(); e != nil {
		t.Fatal(e)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Close did not cancel/join")
	}
}
func TestVersionCacheOnlySuccessAndMtime(t *testing.T) {
	p := fixture(t)
	bin := script(t, p, "aws", `echo probe >> "$TEST_DATA/count"; printf aws-cli/2.1`)
	c := NewVersionCache()
	for n := 0; n < 2; n++ {
		if v := c.Get(context.Background(), bin, p.Env); v == nil || *v != "2.1" {
			t.Fatal(v)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(p.DataDir, "count"))
	if string(raw) != "probe\n" {
		t.Fatalf("uncached %q", raw)
	}
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(bin, future, future)
	c.Get(context.Background(), bin, p.Env)
	raw, _ = os.ReadFile(filepath.Join(p.DataDir, "count"))
	if string(raw) != "probe\nprobe\n" {
		t.Fatal("mtime ignored")
	}
	script(t, p, "bad", `echo miss >> "$TEST_DATA/miss"`)
	bad := filepath.Join(filepath.Dir(bin), "bad")
	c.Get(context.Background(), bad, p.Env)
	c.Get(context.Background(), bad, p.Env)
	raw, _ = os.ReadFile(filepath.Join(p.DataDir, "miss"))
	if string(raw) != "miss\nmiss\n" {
		t.Fatal("failure cached")
	}
}

func TestVersionLiteralRelativePathDoesNotSearchHostPATH(t *testing.T) {
	p := fixture(t)
	name := "otto-private-aws-relative-fixture-7df190"
	bin := script(t, p, name, `printf 'aws-cli/2.relative'`)
	t.Chdir(filepath.Dir(bin))
	v := Version(context.Background(), name, p.Env)
	if v == nil || *v != "2.relative" {
		t.Fatalf("literal relative path probe = %v", v)
	}
	if got := LocateInPath(name, []string{"PATH="}); got == nil || *got != name {
		t.Fatalf("empty PATH source cwd entry %v", got)
	}
}
func TestExistingNonExecutableBinaryCompletesWithoutProbe(t *testing.T) {
	p := fixture(t)
	bin := script(t, p, "aws", `echo forbidden > "$TEST_DATA/probed"`)
	_ = os.Chmod(bin, 0600)
	i := instance(t, p, 0)
	i.Start()
	j := finished(t, i)
	if j.State != Done || !strings.Contains(j.LogTail, "aws already present at "+bin) {
		t.Fatalf("%+v", j)
	}
	s := i.Status(context.Background())
	if !s.Installed || s.Path == nil || *s.Path != bin || s.Version != nil {
		t.Fatalf("presence %+v", s)
	}
	if _, e := os.Stat(filepath.Join(p.DataDir, "probed")); !os.IsNotExist(e) {
		t.Fatal("existing shortcut executed binary")
	}
}
func TestBrewInstallsThroughRealArgvAndVersion(t *testing.T) {
	p := fixture(t)
	script(t, p, "brew", `[ "$#" = 2 ] && [ "$1" = install ] && [ "$2" = awscli ] || exit 6
/bin/mkdir -p "$TEST_DATA/bin"
printf '#!/bin/sh\n[ "$AWS_PAGER" = "" ] || exit 5\nprintf "aws-cli/2.installed\\n"\n' > "$TEST_DATA/bin/aws"
/bin/chmod 700 "$TEST_DATA/bin/aws"`)
	i := instance(t, p, 0)
	i.Start()
	j := finished(t, i)
	if j.State != Done || !strings.Contains(j.LogTail, "aws-cli/2.installed at ") {
		t.Fatalf("%+v", j)
	}
	j.State = Idle
	j.LogTail = "corrupt"
	if i.Snapshot().State != Done {
		t.Fatal("snapshot mutable alias")
	}
}

func TestBareVersionSearchSkipsNonExecutablePATHEntry(t *testing.T) {
	p := fixture(t)
	name := "otto-private-aws-search-fixture-68ae40"
	good := script(t, p, name, `printf aws-cli/2.search`)
	blocked := filepath.Join(t.TempDir(), name)
	if e := os.WriteFile(blocked, []byte("blocked"), 0600); e != nil {
		t.Fatal(e)
	}
	env := []string{"PATH=" + filepath.Dir(blocked) + string(os.PathListSeparator) + filepath.Dir(good)}
	if got := LocateInPath(name, env); got == nil || *got != blocked {
		t.Fatal("discovery must still report first file")
	}
	if got := Version(context.Background(), name, env); got == nil || *got != "2.search" {
		t.Fatalf("spawn PATH must continue after EACCES, got %v", got)
	}
}

func TestCloseDropsInheritedOutputPipesWithoutKillingProcessGroups(t *testing.T) {
	p := fixture(t)
	script(t, p, "brew", `/bin/sleep 1 &
printf ready > "$TEST_DATA/ready"
wait`)
	i := instance(t, p, 0)
	i.Start()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(p.DataDir, "ready")); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("private step never started")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	_ = i.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Close retained canceled output pipes for %s", elapsed)
	}
}

func TestInvalidUTF8OverrideIsAbsentLikeRustEnvVar(t *testing.T) {
	p := fixture(t)
	bin := script(t, p, "aws", `printf aws-cli/2.fixture`)
	p.Env = append(p.Env, "OTTO_AWS_BIN=\xffmissing")
	if got := Locate(p); got == nil || *got != bin {
		t.Fatalf("non-Unicode env override incorrectly authoritative: %v", got)
	}
}
func TestStepNormalExitStillDrainsOutputUntilEOF(t *testing.T) {
	p := fixture(t)
	script(t, p, "brew", `( /bin/sleep 0.2; printf late-output ) &
exit 23`)
	i := instance(t, p, 0)
	start := time.Now()
	i.Start()
	j := finished(t, i)
	if j.State != Failed || !strings.Contains(j.LogTail, "late-output") || time.Since(start) < 150*time.Millisecond {
		t.Fatalf("normal output was truncated %+v", j)
	}
}

func TestPkgDoesNotDeleteDirectoryAtSymlinkDestination(t *testing.T) {
	p := fixture(t)
	link := filepath.Join(p.DataDir, "bin/aws")
	if e := os.MkdirAll(link, 0700); e != nil {
		t.Fatal(e)
	}
	script(t, p, "curl", `printf pkg > "$3"`)
	script(t, p, "installer", `/bin/mkdir -p "$HOME/aws-cli"
printf aws > "$HOME/aws-cli/aws"
printf complete > "$HOME/aws-cli/aws_completer"`)
	i := instance(t, p, 0)
	err := i.installPkg()
	if err == nil || !strings.Contains(err.Error(), "symlink "+link+":") {
		t.Fatalf("directory unexpectedly replaced: %v", err)
	}
	st, e := os.Lstat(link)
	if e != nil || !st.IsDir() {
		t.Fatalf("preexisting directory removed: %v", e)
	}
}
