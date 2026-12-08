//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGitWorkerProcessGroups(t *testing.T) {
	bin := t.TempDir()
	groupFile := filepath.Join(t.TempDir(), "group")
	// Record the Git child's group while it is live and return empty porcelain.
	script := "#!/bin/sh\n/bin/ps -o pgid= -p \"$$\" > \"$OTTO_TEST_GIT_GROUP_FILE\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("OTTO_TEST_GIT_GROUP_FILE", groupFile)
	workerGroup := syscall.Getpgrp()
	repo := t.TempDir()
	for _, operation := range []string{"status", "blame"} {
		for _, mode := range []struct {
			name    string
			setting string
			inherit bool
		}{
			{"managed", "1", true},
			{"standalone", "", false},
			{"other setting", "true", false},
		} {
			t.Run(operation+"/"+mode.name, func(t *testing.T) {
				t.Setenv("OTTO_GIT_IN_WORKER_GROUP", mode.setting)
				input, err := json.Marshal(map[string]any{
					"version": 1,
					"input":   map[string]string{"operation": operation, "path": repo, "file": "fixture"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if reply := process(input, dispatch); reply.Error != "" {
					t.Fatal(reply.Error)
				}
				raw, err := os.ReadFile(groupFile)
				if err != nil {
					t.Fatal(err)
				}
				group, err := strconv.Atoi(strings.TrimSpace(string(raw)))
				if err != nil {
					t.Fatalf("invalid Git process group %q: %v", raw, err)
				}
				if (group == workerGroup) != mode.inherit {
					t.Fatalf("Git process group %d, worker group %d, expected inheritance %t", group, workerGroup, mode.inherit)
				}
			})
		}
	}
}

func TestManagedGitKeepsDirectChildCancellation(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "pid")
	script := "#!/bin/sh\necho \"$$\" > \"$OTTO_TEST_GIT_PID_FILE\"\nexec /bin/sleep 5\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("OTTO_TEST_GIT_PID_FILE", pidFile)
	t.Setenv("OTTO_GIT_IN_WORKER_GROUP", "1")
	t.Setenv("OTTO_GIT_TIMEOUT_SECS", "1")
	repo := t.TempDir()
	for _, operation := range []string{"status", "blame"} {
		t.Run(operation, func(t *testing.T) {
			input, err := json.Marshal(map[string]any{
				"version": 1,
				"input":   map[string]string{"operation": operation, "path": repo, "file": "fixture"},
			})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if reply := process(input, dispatch); reply.Error == "" || time.Since(start) > 3*time.Second {
				t.Fatalf("expected deadline cancellation, received %q after %s", reply.Error, time.Since(start))
			}
			raw, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || pid <= 0 {
				t.Fatalf("invalid Git child pid %q: %v", raw, err)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("Git child %d was not reaped after cancellation: %v", pid, err)
			}
		})
	}
}
