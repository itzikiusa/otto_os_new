package mongodb

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMongoshPreludeAndBoundedOutput(t *testing.T) {
	got := mongoshPrelude("mongodb://u:p\"x\\@h:1/app", "we\"ird")
	want := "db = connect(\"mongodb://u:p\\\"x\\\\@h:1/app\");\ndb = db.getSiblingDB(\"we\\\"ird\");\n"
	if got != want {
		t.Fatalf("prelude %q want %q", got, want)
	}
	out := newScriptOutput(3, 1024)
	out.push([]byte("one\ntw"))
	out.push([]byte("o\r\nthree\nfour\nfive"))
	lines, truncated, tail := out.finish()
	if fmt.Sprint(lines) != "[one two three]" || !truncated || !strings.HasSuffix(tail, "four\nfive") {
		t.Fatalf("%q %v %q", lines, truncated, tail)
	}
	exact := newScriptOutput(2, 1024)
	exact.push([]byte("a\nb\n"))
	_, truncated, _ = exact.finish()
	if truncated {
		t.Fatal("exact cap marked truncated")
	}
	small := newScriptOutput(100, 4)
	small.push([]byte("abcdef\nxyz\n"))
	lines, truncated, _ = small.finish()
	if fmt.Sprint(lines) != "[abcd]" || !truncated {
		t.Fatal(lines, truncated)
	}
	errout := newScriptOutput(0, 0)
	for range 100 {
		errout.push([]byte(strings.Repeat("x", 4096)))
	}
	_, _, tail = errout.finish()
	if len(tail) > 32768 {
		t.Fatalf("unbounded tail %d", len(tail))
	}
}

func TestMongoshPrivateScriptNoCredentialArgvAndCleanup(t *testing.T) {
	for _, mode := range []string{"success", "failure", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var scriptPath string
			runner := mongoshRunner{command: func(ctx context.Context, args ...string) *exec.Cmd {
				for _, arg := range args {
					if strings.Contains(arg, "fixture-password") {
						t.Fatal("credential in argv")
					}
				}
				if len(args) != 4 || args[0] != "--nodb" || args[1] != "--quiet" || args[2] != "--file" {
					t.Fatal(args)
				}
				scriptPath = args[3]
				info, err := os.Stat(scriptPath)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0600 {
					t.Fatal(info.Mode())
				}
				executable, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMongoshFixtureProcess$", "--", scriptPath)
				cmd.Env = append(os.Environ(), "OTTO_MONGOSH_FIXTURE="+mode)
				return cmd
			}}
			// Race-instrumented child processes wait before exit; this positive
			// fixture's budget includes that setup/teardown overhead.
			timeout := 5 * time.Second
			if mode == "timeout" {
				timeout = 60 * time.Millisecond
			}
			result, err := runner.run(context.Background(), "mongodb://u:fixture-password@fixture.invalid:1/app", "chosen", "print('body-fixture')", false, 50, timeout)
			if _, statErr := os.Stat(scriptPath); !os.IsNotExist(statErr) {
				t.Fatalf("private script retained %v", statErr)
			}
			switch mode {
			case "success":
				if err != nil || fmt.Sprint(result.Lines) != "[fixture output]" {
					t.Fatal(result, err)
				}
			case "failure":
				if err == nil || !strings.Contains(err.Error(), "mongosh exited 17") || !strings.Contains(err.Error(), "fixture diagnostic") {
					t.Fatal(err)
				}
			case "timeout":
				if err == nil || !strings.Contains(err.Error(), "timed out after 60ms") {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestMongoshFixtureProcess(t *testing.T) {
	mode := os.Getenv("OTTO_MONGOSH_FIXTURE")
	if mode == "" {
		return
	}
	path := os.Args[len(os.Args)-1]
	body, err := os.ReadFile(path)
	if err != nil {
		os.Exit(98)
	}
	if !strings.Contains(string(body), `db = connect("mongodb://u:fixture-password@fixture.invalid:1/app");`) || !strings.Contains(string(body), `db = db.getSiblingDB("chosen");`) || !strings.HasSuffix(string(body), "print('body-fixture')") {
		os.Exit(97)
	}
	switch mode {
	case "success":
		fmt.Println("fixture output")
		os.Exit(0)
	case "failure":
		fmt.Fprintln(os.Stderr, "fixture diagnostic")
		os.Exit(17)
	case "timeout":
		time.Sleep(30 * time.Second)
		os.Exit(96)
	}
}
