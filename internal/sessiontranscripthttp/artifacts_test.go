package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
)

func TestArtifactConfinementKeepsHumanRootCarveout(t *testing.T) {
	cwd, data, tmp, home, outside := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	for _, root := range []string{cwd, data, tmp} {
		p := filepath.Join(root, "report.html")
		os.WriteFile(p, []byte("private synthetic report"), 0600)
		if _, e := confineArtifact(p, cwd, data, tmp, home, false); e != nil {
			t.Fatal(e)
		}
	}
	external := filepath.Join(outside, "server.pem")
	os.WriteFile(external, []byte("synthetic fixture not a key"), 0600)
	if _, e := confineArtifact(external, cwd, data, tmp, home, true); e != nil {
		t.Fatal("human root external secret-like artifact", e)
	}
	if _, e := confineArtifact(external, cwd, data, tmp, home, false); e == nil {
		t.Fatal("non-human-root outside artifact admitted")
	}
	secret := filepath.Join(cwd, ".ENV")
	os.WriteFile(secret, []byte("SYNTHETIC=only"), 0600)
	if _, e := confineArtifact(secret, cwd, data, tmp, home, false); e == nil {
		t.Fatal("credential filename admitted")
	}
	ssh := filepath.Join(home, ".ssh")
	os.MkdirAll(ssh, 0700)
	s := filepath.Join(ssh, "ordinary.txt")
	os.WriteFile(s, []byte("synthetic fixture"), 0600)
	if _, e := confineArtifact(s, home, data, tmp, home, false); e == nil {
		t.Fatal("credential directory admitted")
	}
	link := filepath.Join(cwd, "escape.html")
	os.Symlink(external, link)
	if _, e := confineArtifact(link, cwd, data, tmp, home, false); e == nil {
		t.Fatal("symlink escaped confinement")
	}
}
func TestArtifactReadCapAndSymlinkSwap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "report")
	os.WriteFile(p, []byte("0123456789"), 0600)
	_, e := readArtifactCapped(p, 8)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.PayloadTooLarge {
		t.Fatal(e)
	}
	target := filepath.Join(t.TempDir(), "other")
	os.WriteFile(target, []byte("synthetic secret"), 0600)
	os.Remove(p)
	os.Symlink(target, p)
	if _, e = readArtifactCapped(p, 100); e == nil {
		t.Fatal("swapped final symlink read")
	}
}

func TestCredentialFilenamesUseSourceASCIICaseOnly(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "report.KEY")
	os.WriteFile(p, []byte("synthetic report"), 0600)
	if _, e := confineArtifact(p, dir, t.TempDir(), t.TempDir(), t.TempDir(), false); e != nil {
		t.Fatalf("source ASCII-only lowercase must not fold Kelvin sign: %v", e)
	}
}

func TestArtifactRootBypassRequiresPersonsCredential(t *testing.T) {
	f := setup(t)
	file := filepath.Join(t.TempDir(), "synthetic-server.pem")
	os.WriteFile(file, []byte("synthetic fixture, not a key"), 0600)
	path := filepath.Join(t.TempDir(), "native.jsonl")
	raw, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "fixture-write", "name": "Write", "input": map[string]any{"file_path": file}}}}})
	os.WriteFile(path, append(raw, '\n'), 0600)
	f.repo.SetTranscriptPath(context.Background(), f.row.ID, path)
	target := "/api/v1/sessions/" + f.row.ID + "/artifacts/" + transcript.ArtifactID(transcript.ArtifactFile, file)
	if w := f.get(t, "root", target); w.Code != 200 {
		t.Fatalf("person root %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest("GET", target, nil)
	r.Header.Set("X-Fixture-User", "root")
	r.Header.Set("X-Fixture-Agent", "1")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != 403 || strings.Contains(w.Body.String(), "not a key") {
		t.Fatalf("agent root %d %s", w.Code, w.Body.String())
	}
}
