package daemonpath

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func envValue(env []string, key string) string {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value
		}
	}
	return ""
}
func TestSourceUsualDirectoriesPrecedeBareLaunchdPath(t *testing.T) {
	home := "/synthetic/home"
	base := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "UNCHANGED=literal"}
	before := append([]string(nil), base...)
	dirs := []string{home + "/.local/bin", home + "/.bun/bin", home + "/.claude/local", home + "/.cargo/bin", home + "/bin", home + "/go/bin", home + "/Library/Application Support/Otto/bin", "/opt/homebrew/bin", "/usr/local/bin"}
	got := Augment(base, Options{IsDir: func(p string) bool {
		for _, d := range dirs {
			if p == d {
				return true
			}
		}
		return false
	}, Probe: func(string, []string, []string) (string, bool) { return "", false }})
	if envValue(got, "PATH") != strings.Join(append(dirs, "/usr/bin:/bin"), ":") {
		t.Fatal("source launchd candidate order not retained")
	}
	if !reflect.DeepEqual(base, before) || envValue(got, "UNCHANGED") != "literal" {
		t.Fatal("caller environment changed")
	}
}
func TestSourceNpmAndGoPrefixesProbeInOrderWithAugmentedEnvironment(t *testing.T) {
	calls := 0
	got := Augment([]string{"HOME=/synthetic", "PATH=/usr/bin:/bin"}, Options{IsDir: func(p string) bool {
		return p == "/synthetic/.local/bin" || p == "/synthetic/npm-prefix/bin" || p == "/synthetic/gopath/bin"
	}, Probe: func(program string, args, env []string) (string, bool) {
		calls++
		if calls == 1 {
			if program != "npm" || !reflect.DeepEqual(args, []string{"prefix", "-g"}) || envValue(env, "PATH") != "/synthetic/.local/bin:/usr/bin:/bin" {
				t.Fatal("npm probe did not use source stage")
			}
			return " /synthetic/npm-prefix\n", true
		}
		if calls != 2 || program != "go" || !reflect.DeepEqual(args, []string{"env", "GOPATH"}) || envValue(env, "PATH") != "/synthetic/npm-prefix/bin:/synthetic/.local/bin:/usr/bin:/bin" {
			t.Fatal("go probe did not use prior prefix stage")
		}
		return "/synthetic/gopath\n", true
	}})
	if calls != 2 || envValue(got, "PATH") != "/synthetic/gopath/bin:/synthetic/npm-prefix/bin:/synthetic/.local/bin:/usr/bin:/bin" {
		t.Fatal("discovered source bin precedence changed")
	}
}
func TestSourceAlreadyPresentCandidatesStayInExistingPosition(t *testing.T) {
	got := Augment([]string{"HOME=/synthetic", "PATH=/synthetic/.local/bin:/usr/bin"}, Options{IsDir: func(p string) bool { return p == "/synthetic/.local/bin" || p == "/synthetic/.bun/bin" }, Probe: func(string, []string, []string) (string, bool) { return "", false }})
	if envValue(got, "PATH") != "/synthetic/.bun/bin:/synthetic/.local/bin:/usr/bin" {
		t.Fatal("existing entry duplicated or reordered")
	}
}
func TestSourceMissingDirectoriesAndFailedOptionalProbesPreservePath(t *testing.T) {
	before := []string{"HOME=/synthetic", "PATH=/usr/bin:/bin"}
	calls := 0
	got := Augment(before, Options{IsDir: func(string) bool { return false }, Probe: func(string, []string, []string) (string, bool) { calls++; return "", false }})
	if !reflect.DeepEqual(got, before) || calls != 2 {
		t.Fatal("optional failure changed environment or skipped source probe")
	}
}
func TestSourceUsesCapturedRawHomeRatherThanDiscoveringAnotherHome(t *testing.T) {
	home := "/synthetic/link/../chosen"
	got := Augment([]string{"HOME=" + home, "PATH=/usr/bin"}, Options{IsDir: func(p string) bool { return p == home+"/.local/bin" }, Probe: func(string, []string, []string) (string, bool) { return "", false }})
	if envValue(got, "PATH") != home+"/.local/bin:/usr/bin" {
		t.Fatal("captured raw HOME was normalized or replaced")
	}
}
func TestNormalDaemonEntryAppliesPathAfterFrozenHelpersBeforeNormalBoot(t *testing.T) {
	source := os.Getenv("OTTO_DAEMON_ENTRY_SOURCE")
	if source == "" {
		source = filepath.Join("..", "..", "cmd", "ottod", "main.go")
	}
	raw, e := os.ReadFile(source)
	if e != nil {
		t.Fatal(e)
	}
	s := string(raw)
	start := strings.Index(s, "func main()")
	end := strings.Index(s[start:], "func run(")
	if start < 0 || end < 0 {
		t.Fatal("normal main not found")
	}
	main := s[start : start+end]
	hook := strings.Index(main, "daemonpath.ApplyProcess(ctx)")
	helper := strings.Index(main, "dispatchRoomOCR(")
	boot := strings.Index(main, "code := run(")
	if hook < 0 || helper < 0 || boot < 0 || hook < helper || hook > boot {
		t.Fatal("normal daemon/desktop-owned boot has no post-helper PATH bootstrap")
	}
}

func TestDerivedEnvironmentCannotMutateCapturedSourceEnvelope(t *testing.T) {
	base := []string{"HOME=/synthetic", "PATH=/usr/bin", "SOURCE_ENVELOPE=unchanged"}
	before := append([]string(nil), base...)
	got := Augment(base, Options{IsDir: func(string) bool { return false }, Probe: func(_ string, _ []string, env []string) (string, bool) { env[0] = "HOME=not-source"; return "", false }})
	if !reflect.DeepEqual(base, before) || !reflect.DeepEqual(got, before) {
		t.Fatal("effective PATH derivation mutated source envelope")
	}
}
func TestCanceledProcessBootstrapDoesNotProbeOrChangePath(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before, had := os.LookupEnv("PATH")
	if ApplyProcess(ctx) == nil {
		t.Fatal("canceled bootstrap accepted")
	}
	after, present := os.LookupEnv("PATH")
	if before != after || had != present {
		t.Fatal("canceled bootstrap mutated process environment")
	}
}
func TestOwnedBootstrapOccursAfterSourceAdmissionBeforeServiceComposition(t *testing.T) {
	path := os.Getenv("OTTO_OWNED_ENTRY_SOURCE")
	if path == "" {
		path = filepath.Join("..", "..", "cmd", "ottod", "desktop_owned.go")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	s := string(raw)
	admitted := strings.Index(s, "admission.ValidateStartup(")
	apply := strings.Index(s, "daemonpath.ApplyProcess(owner)")
	compose := strings.Index(s, "bootOptions := daemon.BootOptions")
	if admitted < 0 || apply < 0 || compose < 0 || apply < admitted || apply > compose {
		t.Fatal("owned PATH bootstrap preceded admission or followed service composition")
	}
}
