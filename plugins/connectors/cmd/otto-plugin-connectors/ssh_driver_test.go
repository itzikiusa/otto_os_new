package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/sshdriver"
)

func TestSSHWorkerServesPlanAndRunsOwnedProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires a POSIX shell")
	}
	dir := t.TempDir()
	fixture := "#!/bin/sh\nprintf 'fixture authentication rejected\\n' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	requests, hostWrite := io.Pipe()
	hostRead, replies := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := serveSSHDriver(requests, replies)
		replies.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		hostRead.Close()
		hostWrite.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	send := json.NewEncoder(hostWrite)
	receive := json.NewDecoder(hostRead)
	call := func(id uint64, operation string, profile sshdriver.Profile) redisResponse {
		t.Helper()
		request := sshRequest{Version: protocolVersion, ID: id, Operation: operation, Profile: profile}
		if err := send.Encode(request); err != nil {
			t.Fatal(err)
		}
		var reply redisResponse
		if err := receive.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.Version != protocolVersion || reply.ID != id {
			t.Fatalf("wrong response envelope: %#v", reply)
		}
		return reply
	}
	profile := sshdriver.Profile{Host: "target.test", User: "dev"}
	planned := call(1, "plan", profile)
	plan, _ := json.Marshal(planned.Output)
	if planned.Error != nil || !strings.Contains(string(plan), `"--","dev@target.test"`) {
		t.Fatalf("plan reply: %#v", planned)
	}
	probed := call(2, "probe", profile)
	probe, _ := json.Marshal(probed.Output)
	if probed.Error != nil || !strings.Contains(string(probe), `"kind":"exit"`) ||
		!strings.Contains(string(probe), `"stderr":"fixture authentication rejected\n"`) {
		t.Fatalf("probe reply: %#v", probed)
	}
	rejected := call(3, "probe", sshdriver.Profile{})
	if rejected.Error == nil || rejected.Error.Code != "invalid" || rejected.Output != nil {
		t.Fatalf("validation reply: %#v", rejected)
	}
}
