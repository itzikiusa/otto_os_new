package product

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBlenderCapturedToolRootsPreserveRawPresenceAndEnvironmentSnapshot(t *testing.T) {
	root := t.TempDir()
	for _, entry := range []string{"absent", "empty", "raw-invalid"} {
		env := []string{"TMPDIR=" + root + "/../raw-temp"}
		if entry == "empty" {
			env = append(env, "HOME=")
		}
		if entry == "raw-invalid" {
			env = append(env, "HOME="+root+"/"+string([]byte{255, 255}))
		}
		got, err := CaptureBlenderToolRoots(env)
		if err != nil || got.Temporary != root+"/../raw-temp" {
			t.Fatal(got, err)
		}
		if entry == "absent" && got.Home != nil {
			t.Fatal("absent HOME invented", got)
		}
		if entry == "empty" && (got.Home == nil || *got.Home != "") {
			t.Fatal("empty raw HOME lost", got)
		}
		if entry == "raw-invalid" && (got.Home == nil || *got.Home != root+"/"+string([]byte{255, 255})) {
			t.Fatal("OS HOME prematurely normalized", got)
		}
	}
	got, err := CaptureBlenderToolRoots([]string{"TMPDIR="})
	if err != nil || got.Temporary != "" {
		t.Fatal("empty source std temporary root changed", got, err)
	}
}
func TestBlenderRenderUsesImmutableCapturedToolRootsOnlyWhenProvided(t *testing.T) {
	t.Setenv("HOME", filepath.Join(t.TempDir(), "unrelated-ambient-home"))
	t.Setenv("TMPDIR", t.TempDir())
	service, _, _, _ := blenderFixture(t, &blenderMock{})
	home := filepath.Join(t.TempDir(), "captured-home")
	temporary := filepath.Join(t.TempDir(), "captured-temp")
	roots := BlenderToolRoots{Home: &home, Temporary: temporary}
	options := service.options
	options.ToolRoots = &roots
	captured, err := NewBlenderService(options)
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close(t.Context())
	originalHome := home
	home = filepath.Join(t.TempDir(), "mutated-home")
	roots.Temporary = filepath.Join(t.TempDir(), "mutated-temp")
	command := captured.renderCommand("/private/blender", "/owned/scene.py", "/owned", true)
	if command.Program != "/usr/bin/sandbox-exec" || len(command.Args) < 3 || !strings.Contains(command.Args[1], originalHome) || !strings.Contains(command.Args[1], temporary) || strings.Contains(command.Args[1], home) || strings.Contains(command.Args[1], roots.Temporary) {
		t.Fatal("render did not use immutable captured source roots", command)
	}
	plain := captured.renderCommand("/private/blender", "/owned/scene.py", "/owned", false)
	if plain.Program != "/private/blender" || strings.Join(plain.Args, "|") != "-b|--python|/owned/scene.py|--|--out|/owned" {
		t.Fatal("unconfined source command changed", plain)
	}
}
