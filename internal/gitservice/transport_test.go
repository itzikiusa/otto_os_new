package gitservice

import (
	"context"
	"os"
	"os/exec"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTransportAskpassConfinesActualDestinationAndDoesNotSerializeSecret(t *testing.T) {
	t.Parallel()
	account := Account{Provider: "gitlab", APIBaseURL: ptr("https://gitlab.example:8443")}
	credential, err := NewTransportCredential("fixture-token", account, ptr("https://git.example:8443/team/app.git"))
	if err != nil {
		t.Fatal(err)
	}
	helper, err := credential.Askpass()
	if err != nil {
		t.Fatal(err)
	}
	defer helper.Close()
	for _, sample := range []struct {
		prompt  string
		allowed bool
	}{{"Password for 'https://u@gitlab.example:8443': ", true}, {"Username for 'https://git.example:8443/team/app': ", true}, {"Password for 'https://gitlab.example.evil:8443': ", false}, {"Password for 'http://gitlab.example:8443': ", false}, {"Password for 'https://gitlab.example:8443@evil.example': ", false}, {"Enter passphrase for key '/tmp/key': ", false}} {
		cmd := exec.CommandContext(context.Background(), helper.Path(), sample.prompt)
		cmd.Env = append(os.Environ(), helper.Environment()...)
		out, err := cmd.Output()
		if (err == nil) != sample.allowed {
			t.Fatalf("prompt=%s allowed=%v err=%v out=%q", sample.prompt, sample.allowed, err, out)
		}
		if !sample.allowed && len(out) > 0 {
			t.Fatal("denied prompt leaked secret")
		}
	}
	if strings.Contains(credential.String(), "fixture-token") {
		t.Fatal("credential debug leaked token")
	}
	for _, sample := range []string{"", "--upload-pack=evil", "/local/path", "file:///local/path", "https://host/no space", "https://host"} {
		if err := ValidateRemoteURL(sample); err == nil {
			t.Fatalf("accepted unsafe clone URL %q", sample)
		}
	}
}
func TestCloneUsesRealLocalBareFixtureAndIdleDeadline(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	writeFixture(t, root, "file", "fixture\n")
	sha := commitFixture(t, git, "file")
	bare := filepath.Join(t.TempDir(), "origin.git")
	fixtureGit(t, root, "clone", "--bare", root, bare)
	environment := []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=url.file://" + filepath.ToSlash(filepath.Dir(bare)) + "/.insteadOf", "GIT_CONFIG_VALUE_0=https://clone-fixture.invalid/", "GIT_CONFIG_KEY_1=protocol.file.allow", "GIT_CONFIG_VALUE_1=always"}
	clone := New(t.TempDir(), Options{Environment: environment})
	defer clone.Close()
	destination := filepath.Join(t.TempDir(), "clone")
	if err := clone.Clone(context.Background(), "https://clone-fixture.invalid/origin.git", destination, nil, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, destination, "rev-parse", "HEAD"); got != sha {
		t.Fatalf("clone head=%s want=%s", got, sha)
	}
	shim := filepath.Join(t.TempDir(), "git-fixture")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	idle := New(t.TempDir(), Options{GitBinary: shim, CloneIdleTimeout: 100 * time.Millisecond})
	defer idle.Close()
	err := idle.Clone(context.Background(), "https://clone-fixture.invalid/repo.git", filepath.Join(t.TempDir(), "repo"), nil, nil)
	errorKind(t, err, core.Upstream)
}
