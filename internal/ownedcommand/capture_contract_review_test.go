package ownedcommand

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestOwnedCommandCaptureContractWithoutLaunch(t *testing.T) {
	stdout, e := os.CreateTemp(t.TempDir(), "stdout")
	if e != nil {
		t.Fatal(e)
	}
	defer stdout.Close()
	stderr, e := os.CreateTemp(t.TempDir(), "stderr")
	if e != nil {
		t.Fatal(e)
	}
	defer stderr.Close()
	environment := []string{"PATH=private-only"}
	c := Command{Program: "/resolved/path", Args: []string{"literal"}, Dir: "relative/../cwd"}
	cmd := exec.Command(c.Program, c.Args...)
	configureCommandIO(cmd, c, stdout, stderr, environment)
	if cmd.Args[0] != c.Program || cmd.Stdout != stdout || cmd.Stderr != stderr || cmd.Stdin != nil || cmd.Dir != c.Dir || cmd.WaitDelay != 0 {
		t.Fatal("default capture contract changed", cmd)
	}
	environment[0] = "PATH=mutated"
	if cmd.Env[0] != "PATH=private-only" {
		t.Fatal("executor environment was borrowed")
	}
	var bounded bytes.Buffer
	c.Argv0 = "original-name"
	c.IgnoreStdout = true
	c.Stderr = &bounded
	c.WaitDelay = time.Second
	cmd = exec.Command(c.Program, c.Args...)
	configureCommandIO(cmd, c, stdout, stderr, []string{})
	if cmd.Args[0] != "original-name" || cmd.Stdout != nil || cmd.Stderr != &bounded || cmd.WaitDelay != time.Second || cmd.Env == nil || len(cmd.Env) != 0 {
		t.Fatal("explicit Codex capture contract lost", cmd)
	}
}
