package engines

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRootOnlyRecapTranscribeActualPrivateProgram(t *testing.T) {
	requireProcess(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "recognizer")
	model := filepath.Join(dir, "model.bin")
	if e := os.WriteFile(model, []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	script := "#!/bin/sh\nwhile [ \"$#\" -gt 0 ]; do\n case \"$1\" in --output-file) shift; out=\"$1\";; esac\n shift\ndone\nprintf '%s' '{\"transcription\":[{\"text\":\" שלום \",\"offsets\":{\"from\":0,\"to\":900}}]}' > \"$out.json\"\n"
	if e := os.WriteFile(exe, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	segments, e := Transcribe(context.Background(), Config{exe, model, "he", 2}, wav(16000))
	if e != nil || len(segments) != 1 || segments[0].Text != "שלום" {
		t.Fatal(segments, e)
	}
}
func TestRootOnlyRecapCapabilitiesActualPrivateLogin(t *testing.T) {
	requireProcess(t)
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if e := os.WriteFile(codex, []byte("#!/bin/sh\nprintf 'Logged in with ChatGPT' >&2\n"), 0700); e != nil {
		t.Fatal(e)
	}
	model := filepath.Join(dir, "model.bin")
	f, e := os.OpenFile(model, os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	e = f.Truncate(1000001)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	c, e := Capabilities(context.Background(), Config{codex, model, "he", 2})
	if e != nil || !c.SpeechReady || !c.CodexSubscriptionReady {
		t.Fatal(c, e)
	}
}
