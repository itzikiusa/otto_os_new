//go:build darwin || linux

package scripts

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestExitObservationNeverReapsOwnedChild(t *testing.T) {
	for _, delay := range []time.Duration{0, 25 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			command := exec.Command(executable, "-test.run=^TestScriptProcessPeer$", "--", "--scripts-process-peer")
			raw, _ := json.Marshal(processJob("default", ""))
			command.Stdin = bytes.NewReader(raw)
			command.Stdout = io.Discard
			command.Stderr = io.Discard
			command.Env = []string{}
			command.Dir = t.TempDir()
			prepareProcess(command)
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
			time.Sleep(delay)
			exited, join, err := observeExit(command)
			if err != nil {
				t.Fatal(err)
			}
			defer join()
			select {
			case err := <-exited:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("owned exit observation blocked")
			}
			if err := command.Wait(); err != nil {
				t.Fatal("observer reaped or changed actual owned status", err)
			}
			assertReaped(t, command.Process.Pid)
		})
	}
}
