package daemon

import (
	"errors"
	"otto/internal/pty"
	"reflect"
	"testing"
)

func TestSourceTrustedEntrySessionHolderCompositionWithoutLaunch(t *testing.T) {
	cfg, err := sessionHolderConfig("/tmp/source-parity", BootOptions{})
	if err != nil || cfg != nil {
		t.Fatal("generic embedder acquired implicit executable capability", cfg, err)
	}
	const executable = "/private/fixture/finished-ottod"
	cfg, err = sessionHolderConfig("/tmp/source-parity", BootOptions{SessionHolders: SessionHoldersForExecutable(executable)})
	if err != nil || cfg == nil || cfg.Dir != "/tmp/source-parity/pty-holders" || cfg.Launcher.Program != executable || !reflect.DeepEqual(cfg.Launcher.Args, []string{"pty-holder"}) {
		t.Fatal("trusted entry durable composition missing", cfg, err)
	}
	cfg.Launcher.Args[0] = "mutated"
	cfg, err = sessionHolderConfig("/tmp/source-parity", BootOptions{SessionHolders: SessionHoldersForExecutable(executable)})
	if err != nil || cfg.Launcher.Args[0] != "pty-holder" {
		t.Fatal("factory shared mutable args", cfg, err)
	}
	marker := errors.New("private factory rejection")
	_, err = sessionHolderConfig("/tmp/unused", BootOptions{SessionHolders: func(string) (*pty.HolderConfig, error) { return nil, marker }})
	if !errors.Is(err, marker) {
		t.Fatal(err)
	}
	if _, err = SessionHoldersForExecutable("relative-ottod")("/tmp/unused"); err == nil {
		t.Fatal("relative helper accepted")
	}
}
