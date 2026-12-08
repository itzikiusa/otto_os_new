//go:build scriptprocess

package scripts

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"testing"
	"time"

	"otto/internal/sqlast"
)

type observedSyntaxWorker struct {
	command *exec.Cmd
	input   io.WriteCloser
	output  io.ReadCloser
}

func (w *observedSyntaxWorker) Stdin() io.WriteCloser { return w.input }
func (w *observedSyntaxWorker) Stdout() io.ReadCloser { return w.output }
func (w *observedSyntaxWorker) Kill() error           { return w.command.Process.Kill() }
func (w *observedSyntaxWorker) Wait() error           { return w.command.Wait() }

// Same explicit owned artifact, separate SQL protocol child, independent pipes.
// No installed daemon/profile and no ambient environment or inherited extra FDs.
// Return a joined checker: callers must defer it before starting scripts.
func actualSyntaxSurvivor(t *testing.T, executable string) func() {
	t.Helper()
	private := t.TempDir()
	var mu sync.Mutex
	starts := 0
	pid := 0
	probes := 0
	var failures []string
	start := func(ctx context.Context, path string) (sqlast.Worker, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		command := exec.Command(path)
		command.Env = []string{}
		command.Dir = private
		command.Stderr = io.Discard
		input, err := command.StdinPipe()
		if err != nil {
			return nil, err
		}
		output, err := command.StdoutPipe()
		if err != nil {
			input.Close()
			return nil, err
		}
		if err = command.Start(); err != nil {
			input.Close()
			output.Close()
			return nil, err
		}
		mu.Lock()
		starts++
		pid = command.Process.Pid
		mu.Unlock()
		return &observedSyntaxWorker{command, input, output}, nil
	}
	client, err := sqlast.NewClient(sqlast.ClientOptions{Executable: executable, RequestTimeout: 2 * time.Second, IdleTimeout: time.Minute, QueueCapacity: 8, Start: start})
	if err != nil {
		t.Fatal(err)
	}
	probe := func() error {
		doc, err := client.Parse(context.Background(), sqlast.Postgres, "SELECT 1")
		if err != nil || doc == nil {
			return fmt.Errorf("real syntax parse: %v", err)
		}
		matched, err := client.IsMatch(context.Background(), `\p{Greek}+`, "αβ")
		if err != nil || !matched {
			return fmt.Errorf("real Rust regex: matched=%v error=%v", matched, err)
		}
		mu.Lock()
		probes++
		mu.Unlock()
		return nil
	}
	if err = probe(); err != nil {
		client.Close()
		t.Fatal(err)
	}
	mu.Lock()
	initialPID := pid
	mu.Unlock()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if err := probe(); err != nil {
					mu.Lock()
					failures = append(failures, err.Error())
					mu.Unlock()
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		if err := probe(); err != nil {
			t.Error("syntax worker failed after script", err)
		}
		mu.Lock()
		count, finalPID, totalProbes := starts, pid, probes
		errs := append([]string(nil), failures...)
		mu.Unlock()
		if count != 1 || finalPID != initialPID || totalProbes < 3 || len(errs) != 0 {
			t.Error("disjoint SQL/regex worker restarted or failed", count, initialPID, finalPID, errs)
		}
		t.Logf("mixed-syntax-survivor pid=%d starts=%d successful_mixed_probes=%d failures=%d", initialPID, count, totalProbes, len(errs))
		if err := client.Close(); err != nil {
			t.Error(err)
		}
		assertReaped(t, initialPID)
	}
}

func TestCandidateActualMixedSyntaxSurvivesScriptStops(t *testing.T) {
	executable := explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE")
	finish := actualSyntaxSurvivor(t, executable)
	defer finish()
	// These invoke the same real ConfinedRunner path while the shared long-lived
	// syntax child repeatedly parses/matches before, during and after each stop.
	t.Run("wall", TestCandidateActualWallTimeout)
	t.Run("crash", TestCandidateActualOwnerSignalCrash)
	t.Run("cancel_close", TestCandidateActualCancelAndClose)
}
