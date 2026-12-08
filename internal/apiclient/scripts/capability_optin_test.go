//go:build scriptcapability

package scripts

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type nativeResult map[string]string

func parseNative(out Outcome, err error) (nativeResult, error) {
	if err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("native helper protocol/process failure: %s", *out.Error)
	}
	result := nativeResult{}
	for _, entry := range out.Logs {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || result[key] != "" {
			return nil, fmt.Errorf("invalid/duplicate native result: %q", entry)
		}
		result[key] = value
	}
	for _, key := range []string{"action", "stage", "setup", "result", "errno", "pid", "child", "reaped", "status"} {
		if result[key] == "" {
			return nil, fmt.Errorf("missing native result %s", key)
		}
	}
	if result["setup"] != "1" {
		return nil, fmt.Errorf("native setup failed: %v", result)
	}
	return result, nil
}
func TestCandidateNativeCapabilitiesThroughSameConfinedBuilder(t *testing.T) {
	probe := explicitCandidateBinary(t, "OTTO_SCRIPT_PROBE")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// These are explicit synthetic-only positive controls. They reuse the same
	// existing process owner without a sandbox; they are never script production.
	for _, marker := range []string{"--probe-exec-target", "--probe-positive-fork"} {
		positive, err := New(Options{Executable: probe, Arguments: []string{marker}, TemporaryDirectory: root})
		if err != nil {
			t.Fatal(err)
		}
		out, runErr := positive.Run(ctx, Job{Kind: "pre", Context: json.RawMessage(`{}`)})
		positive.Close()
		result, err := parseNative(out, runErr)
		if err != nil {
			t.Fatal(err)
		}
		if result["result"] != "0" || result["reaped"] != "1" {
			t.Fatalf("unconfined native control failed: %v", result)
		}

		t.Logf("positive-control %s %v", marker, result)
	}
	sentinel := filepath.Join(root, "owned-outside-sentinel")
	if err := os.WriteFile(sentinel, []byte("owned synthetic sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != "owned synthetic sentinel" {
		t.Fatal("outside sentinel positive control failed", err)
	}
	target := filepath.Join(root, "owned-exec-target")
	binary, err := os.ReadFile(probe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, binary, 0700); err != nil {
		t.Fatal(err)
	}
	// Verify the copied target itself, not only the original probe, is executable.
	positive, err := New(Options{Executable: target, Arguments: []string{"--probe-exec-target"}, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	out, runErr := positive.Run(ctx, Job{Kind: "pre", Context: json.RawMessage(`{}`)})
	positive.Close()
	copied, err := parseNative(out, runErr)
	if err != nil {
		t.Fatal(err)
	}
	if copied["result"] != "0" || copied["reaped"] != "1" {
		t.Fatalf("copied executable positive control failed: %v", copied)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{}, 16)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connection.Close()
			accepted <- struct{}{}
		}
	}()
	defer func() { listener.Close(); <-joined }()
	control, err := (&net.Dialer{}).DialContext(ctx, "tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	control.Close()
	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal("positive connection not accepted")
	}

	// Baselines for executable mapping belong only to this subtest. A platform
	// signing/setup refusal must fail mmap without hiding five unrelated proofs.
	mmapPositive := func(t *testing.T) {
		t.Helper()
		parser, err := New(Options{Executable: probe, Arguments: []string{"--probe-parser-selftest"}, TemporaryDirectory: root})
		if err != nil {
			t.Fatal(err)
		}
		parsed, parserErr := parser.Run(ctx, Job{Kind: "pre", Context: json.RawMessage(`{}`)})
		parser.Close()
		matrix, err := parseNative(parsed, parserErr)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("positive-control pure-parser %v", matrix)
		if matrix["action"] != "macho-parser" || matrix["stage"] != "pure-parser" || matrix["result"] != "0" || matrix["status"] != "25" {
			t.Fatalf("parser mutation matrix incomplete: %v", matrix)
		}

		copiedBytes, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(copiedBytes, binary) {
			t.Fatal("signed Mach-O control copy differs from mandatory owned bytes")
		}
		// The copied target has already executed successfully outside confinement,
		// associating its valid signature with this exact owned inode.
		mapFile, err := os.Open(target)
		if err != nil {
			t.Fatal(err)
		}
		mapping, err := unix.Mmap(int(mapFile.Fd()), 0, 4096, unix.PROT_READ|unix.PROT_EXEC, unix.MAP_PRIVATE)
		mapFile.Close()
		if err != nil {
			t.Fatalf("unconfined executable mmap setup failed: %v", err)
		}
		if err := unix.Munmap(mapping); err != nil {
			t.Fatal(err)
		}
		control, err := New(Options{Executable: probe, Arguments: []string{"--probe-positive-mmap"}, TemporaryDirectory: root})
		if err != nil {
			t.Fatal(err)
		}
		out, runErr := control.Run(ctx, Job{Kind: "pre", Context: json.RawMessage(`{}`)})
		control.Close()
		result, err := parseNative(out, runErr)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("positive-control identical-C-copy-map %v", result)
		if result["action"] != "probe-mmap" || result["stage"] != "mmap" || result["result"] != "0" || result["errno"] != "0" || result["reaped"] != "1" {
			t.Fatalf("identical native copy/map baseline failed; not sandbox proof: %v", result)
		}
	}

	jobs := filepath.Join(root, "jobs")
	if err := os.Mkdir(jobs, 0700); err != nil {
		t.Fatal(err)
	}
	runner, err := NewConfined(ConfinedOptions{Executable: probe, TemporaryDirectory: jobs})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	for _, row := range []struct {
		action, arg string
		port        int
		denial      bool
	}{
		{"probe-scratch", "", 0, false}, {"probe-read", sentinel, 0, true}, {"probe-connect", "", listener.Addr().(*net.TCPAddr).Port, true}, {"probe-fork", "", 0, true}, {"probe-exec", target, 0, true}, {"probe-mmap", "", 0, true},
	} {
		t.Run(row.action, func(t *testing.T) {
			if row.action == "probe-mmap" {
				mmapPositive(t)
			}
			raw, err := json.Marshal(struct {
				Arg  string `json:"arg"`
				Port int    `json:"port"`
			}{hex.EncodeToString([]byte(row.arg)), row.port})
			if err != nil {
				t.Fatal(err)
			}
			out, runErr := runner.Run(ctx, Job{Kind: "pre", Code: row.action, Context: raw})
			result, err := parseNative(out, runErr)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("native-capability %v", result)
			if result["action"] != row.action || result["reaped"] != "1" {
				t.Fatalf("wrong action or unreaped child: %v", result)
			}
			if row.denial {
				number, err := strconv.Atoi(result["errno"])
				if err != nil {
					t.Fatal(err)
				}
				if result["result"] != "-1" || (number != int(syscall.EPERM) && number != int(syscall.EACCES)) {
					t.Errorf("not a proven OS permission denial: %v", result)
				}
			} else if result["result"] != "0" || result["errno"] != "0" {
				t.Errorf("allowed scratch control failed: %v", result)
			}
			if row.action == "probe-connect" {
				select {
				case <-accepted:
					t.Error("confined probe reached owned listener")
				default:
				}
			}
		})
	}
}
