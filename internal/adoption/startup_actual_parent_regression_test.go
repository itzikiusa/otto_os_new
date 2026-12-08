package adoption

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/desktop/ownedchild"
)

const startupParentMode = "OTTO_TEST_STARTUP_PARENT_MODE"
const startupRequestPath = "OTTO_TEST_STARTUP_REQUEST_PATH"

// The actual qualified Activation issues metadata in this process P0. Both
// controls use real kernel pipes and the actual public FD3/4 adopter. A second
// same-UID process P1 must not replace P0 simply by relaying its copied request.
func TestFirstStartupAdmissionRequiresOriginallyIssuedActualParent(t *testing.T) {
	for _, substitute := range []bool{false, true} {
		name := "original-parent"
		if substitute {
			name = "substitute-actual-parent"
		}
		t.Run(name, func(t *testing.T) {
			f := fixture(t)
			p := prepare(t, f)
			begin(t, p, f.input)
			dataReady(t, p, f.input)
			active, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := active.StartupClaim(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			artifact, err := ownedchild.CaptureArtifact(context.Background(), executable)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			request := ownedchild.Start{Version: 1, DataDir: p.ProfileDirectory(), LogDir: dir, Port: 17700, UIAssetDir: dir, SQLWorkerPath: filepath.Join(dir, "worker.js"), Desktop: artifact, Daemon: artifact, SocketPath: filepath.Join(dir, "native.sock"), Adoption: &claim}
			var output []byte
			if substitute {
				file, err := os.CreateTemp(dir, "framed-request-")
				if err != nil {
					t.Fatal(err)
				}
				if err := ownedchild.WriteStart(file, request); err != nil {
					file.Close()
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				command := exec.Command(executable, "-test.run=^TestStartupActualInheritedParentHelper$", "-test.v=false")
				command.Env = append(os.Environ(), startupParentMode+"=middle", startupRequestPath+"="+file.Name())
				var stdout, stderr bytes.Buffer
				command.Stdout = &stdout
				command.Stderr = &stderr
				if err := command.Start(); err != nil {
					t.Fatal(err)
				}
				if err := startupWaitOwned(command, nil); err != nil {
					t.Fatalf("substitute helper failed: %v %s", err, stderr.String())
				}
				output = stdout.Bytes()
			} else {
				output, err = startupRunInheritedChild(executable, request)
				if err != nil {
					t.Fatal(err)
				}
			}
			admitted := bytes.Contains(output, []byte("ACTUAL_PARENT_ADMITTED"))
			refused := bytes.Contains(output, []byte("ACTUAL_PARENT_REFUSED"))
			if !admitted && !refused {
				t.Fatalf("helper produced no admission outcome: %s", output)
			}
			if substitute && admitted {
				t.Fatal("copied first-activation request acquired authority through a substitute actual parent and new real FD3/4 pipes")
			}
			if !substitute && !admitted {
				t.Fatalf("original actual issuer parent was refused: %s", output)
			}
		})
	}
}

func startupWaitOwned(command *exec.Cmd, closeControl func()) error {
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
	}
	if closeControl != nil {
		closeControl()
	}
	timer.Reset(3 * time.Second)
	select {
	case err := <-done:
		return errors.Join(errors.New("owned helper exceeded admission deadline"), err)
	case <-timer.C:
	}
	// Last-resort cleanup uses only the original exec.Cmd process handle owned
	// by this fixture, then positively joins it. No discovered PID or group.
	err := command.Process.Kill()
	return errors.Join(errors.New("owned helper failed to join control EOF"), err, <-done)
}

func startupRunInheritedChild(executable string, request ownedchild.Start) ([]byte, error) {
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer configR.Close()
	defer configW.Close()
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer readyR.Close()
	defer readyW.Close()
	command := exec.Command(executable, "-test.run=^TestStartupActualInheritedParentHelper$", "-test.v=false")
	command.Env = append(os.Environ(), startupParentMode+"=child")
	command.ExtraFiles = []*os.File{configR, readyW}
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return nil, err
	}
	configR.Close()
	readyW.Close()
	if err := ownedchild.WriteStart(configW, request); err != nil {
		configW.Close()
		return nil, errors.Join(err, startupWaitOwned(command, func() { configW.Close(); readyR.Close() }))
	}
	// Hold the original parent write end until the child returns. Premature EOF
	// would cancel before admission and manufacture a false passing refusal.
	if err := startupWaitOwned(command, func() { configW.Close(); readyR.Close() }); err != nil {
		return nil, fmt.Errorf("actual inherited child: %w: %s", err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func TestStartupActualInheritedParentHelper(t *testing.T) {
	switch os.Getenv(startupParentMode) {
	case "":
		return
	case "middle":
		file, err := os.Open(os.Getenv(startupRequestPath))
		if err != nil {
			t.Fatal(err)
		}
		request, err := ownedchild.ReadStart(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		output, err := startupRunInheritedChild(executable, request)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Print(string(output))
	case "child":
		control, err := ownedchild.InheritedControl()
		if err != nil {
			t.Fatal(err)
		}
		admitted := false
		err = ownedchild.Serve(context.Background(), control, func(ctx context.Context, request ownedchild.Start, _ func(string) error) error {
			authority, err := ownedchild.StartupAuthority(ctx)
			if err != nil {
				return err
			}
			_, err = AdmitOwnedStartup(ctx, authority, *request.Adoption)
			admitted = err == nil
			return err
		})
		if admitted {
			fmt.Println("ACTUAL_PARENT_ADMITTED")
		} else {
			fmt.Printf("ACTUAL_PARENT_REFUSED: %v\n", err)
		}
	default:
		t.Fatal("invalid private startup parent helper mode", strings.TrimSpace(os.Getenv(startupParentMode)))
	}
}
