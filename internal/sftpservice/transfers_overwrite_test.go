package sftpservice

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/sftpruntime"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransferOverwriteQueryParamUploadAndDownload(t *testing.T) {
	f := setup(t)
	remote := memoryRemote(f)
	base := f.runner.fn
	// Simulate an SFTP v3 server where rename refuses to overwrite an existing destination.
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		batch := string(c.Input)
		if strings.HasPrefix(batch, "rename ") {
			m := quoted.FindAllStringSubmatch(batch, -1)
			if len(m) >= 2 {
				if _, exists := remote.Load(m[1][1]); exists {
					return sftpruntime.Output{ExitCode: 1, Stderr: []byte("Failure: destination exists")}, nil
				}
			}
		}
		return base(ctx, c)
	}

	remote.Store("/dest", []byte("original"))
	local := filepath.Join(f.tmp, "replacement")
	if err := os.WriteFile(local, []byte("updated-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	uploadBody, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})

	// Without overwrite=true, strict SFTP rename failure does not remove existing destination.
	w := req(t, f, "POST", "transfers", string(uploadBody))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	v := waitTransfer(t, f, transferOf(t, w.Body.Bytes()).ID, "outcome_unknown")
	if v.Error == nil {
		t.Fatal(v)
	}
	got, ok := remote.Load("/dest")
	if !ok || string(got.([]byte)) != "original" {
		t.Fatalf("non-overwrite upload altered existing destination: %v %q", ok, got)
	}

	// With ?overwrite=true, upload replaces the existing destination cleanly.
	w = req(t, f, "POST", "transfers?overwrite=true", string(uploadBody))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	v = waitTransfer(t, f, transferOf(t, w.Body.Bytes()).ID, "completed")
	if v.Bytes != 13 || v.Error != nil {
		t.Fatal(v)
	}
	got, ok = remote.Load("/dest")
	if !ok || string(got.([]byte)) != "updated-bytes" {
		t.Fatalf("overwrite upload did not update destination: %v %q", ok, got)
	}

	// Download without overwrite=true still rejects existing local destination with 409.
	dlTarget := filepath.Join(f.tmp, "existing-local")
	if err := os.WriteFile(dlTarget, []byte("old-local"), 0600); err != nil {
		t.Fatal(err)
	}
	dlBody, _ := json.Marshal(map[string]any{"direction": "download", "local_path": dlTarget, "remote_path": "/dest"})
	w = req(t, f, "POST", "transfers", string(dlBody))
	if w.Code != 409 {
		t.Fatalf("expected 409 for existing download target without overwrite, got %d %s", w.Code, w.Body.String())
	}

	// Download with ?overwrite=true replaces the existing local file atomically.
	w = req(t, f, "POST", "transfers?overwrite=true", string(dlBody))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	v = waitTransfer(t, f, transferOf(t, w.Body.Bytes()).ID, "completed")
	raw, err := os.ReadFile(dlTarget)
	if err != nil || string(raw) != "updated-bytes" || v.Bytes != 13 {
		t.Fatalf("overwrite download failed: raw=%q err=%v transfer=%+v", string(raw), err, v)
	}

	// Invalid or duplicate overwrite query params are rejected with 400.
	for _, action := range []string{"transfers?overwrite=yes", "transfers?overwrite=TRUE", "transfers?overwrite=true&overwrite=false"} {
		w = req(t, f, "POST", action, string(uploadBody))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "Failed to deserialize query string") {
			t.Fatalf("%s: status=%d body=%s", action, w.Code, w.Body.String())
		}
	}
}
