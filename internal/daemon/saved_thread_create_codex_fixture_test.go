//go:build darwin && arm64

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/codexapp"
	"otto/internal/spa"
)

type pinnedCodexCreateStarter struct {
	life                     context.Context
	root, directory, program string
	plugins                  *spa.FirstPartyPluginUI
	worker                   spa.VerifiedFirstPartyWorker
}

var _ SavedThreadStarter = (*pinnedCodexCreateStarter)(nil)

// Use only in the assigned private Seatbelt lane. The prepared executable and
// environment belong to this fixture and never come from an HTTP request.
func newPinnedCodexCreateStarter(t *testing.T, life context.Context) *pinnedCodexCreateStarter {
	t.Helper()
	if os.Getenv("OTTO_TEST_THREADS_CREATE_CODEX") != "1" {
		t.Skip("requires the assigned private Codex fixture lane and exact artifact pins")
	}
	fake := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_FAKE", savedPackageFakeSHA)
	worker := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_CANDIDATE", savedPackageCandidateSHA)
	manifest := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_UI", savedPackageUIManifestSHA)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	directory, program := filepath.Join(root, "workspace"), filepath.Join(root, "otto-fake-codex")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, fake, 0o500); err != nil {
		t.Fatal(err)
	}
	plugins := spa.NewFirstPartyPluginUI(savedWorkerTestPackage(t, root, worker, savedPackageCandidateSHA, manifest))
	selected, ok := plugins.ResolveActive("threads")
	if !ok || selected.Worker.Path == "" || selected.Worker.SHA256 != savedPackageCandidateSHA {
		t.Fatal("pinned Threads selection is unavailable")
	}
	return &pinnedCodexCreateStarter{life: life, root: root, directory: directory, program: program, plugins: plugins, worker: selected.Worker}
}

const pinnedCreateApproval = "untrusted"
const pinnedCreateSandbox = "read-only"

type pinnedCodexCreateReply struct {
	Thread struct {
		ID        string `json:"id"`
		CWD       string `json:"cwd"`
		Ephemeral bool   `json:"ephemeral"`
		Status    struct {
			Type string `json:"type"`
		} `json:"status"`
	} `json:"thread"`
	CWD      string `json:"cwd"`
	Model    string `json:"model"`
	Approval string `json:"approvalPolicy"`
	Sandbox  string `json:"sandbox"`
}

func (f *pinnedCodexCreateStarter) Create(ctx context.Context, spec SavedThreadCreateSpec, admit func() error) (SavedThreadConnection, error) {
	if admit == nil || spec.ID == "" || spec.Provider != "codex" || spec.NativeThreadID != "" ||
		spec.CWD != f.directory || spec.WorkspaceRoot != f.directory || spec.AccessMode != "approval-required" ||
		(spec.Model != "" && spec.Model != "fake-model") {
		return nil, errors.New("unexpected private Codex launch facts")
	}
	authorize := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		selection, ok := f.plugins.ResolveActive("threads")
		if !ok || selection.Worker != f.worker {
			return errors.New("pinned Threads selection changed")
		}
		return admit()
	}
	if err := authorize(); err != nil {
		return nil, err
	}
	owned, cancel := context.WithCancel(f.life)
	unregister := context.AfterFunc(ctx, cancel)
	client, err := codexapp.Open(owned, codexapp.Options{
		Program: f.program, Dir: f.directory, Args: []string{"app-server"},
		Env: []string{"HOME=" + f.root, "TMPDIR=" + f.root, "CODEX_HOME=" + f.root, "OTTO_FAKE_STATE_DIR=" + f.root,
			"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C"},
		ClientName: "otto", ClientVersion: "fixture", ExperimentalAPI: true,
	})
	if err != nil {
		unregister()
		cancel()
		return nil, err
	}
	keep := false
	defer func() {
		unregister()
		if !keep {
			cancel()
			_ = client.Close()
		}
	}()
	params := map[string]string{"cwd": f.directory, "approvalPolicy": pinnedCreateApproval, "sandbox": pinnedCreateSandbox}
	if spec.Model != "" {
		params["model"] = spec.Model
	}
	var reply pinnedCodexCreateReply
	if err := client.CallChecked(ctx, "thread/start", params, &reply, savedCodexWriteLease(authorize)); err != nil {
		return nil, err
	}
	if !validPinnedCodexCreateReply(reply, spec) {
		return nil, errors.New("invalid pinned Codex thread/start acknowledgement")
	}
	if !unregister() || ctx.Err() != nil || owned.Err() != nil {
		return nil, errors.New("private Codex startup was cancelled")
	}
	spec.NativeThreadID = reply.Thread.ID
	keep = true
	return &packageSavedCodexConnection{client: client, cancel: cancel, saved: spec.SavedThreadResume, plugins: f.plugins, worker: f.worker}, nil
}

func validPinnedCodexCreateReply(reply pinnedCodexCreateReply, spec SavedThreadCreateSpec) bool {
	thread := reply.Thread
	suffix, hasPrefix := strings.CutPrefix(thread.ID, "fake-th-")
	pid, err := strconv.Atoi(suffix)
	return hasPrefix && err == nil && pid > 0 && thread.ID != spec.ID && !thread.Ephemeral &&
		(thread.CWD == "" || thread.CWD == spec.CWD) && (reply.CWD == "" || reply.CWD == spec.CWD) &&
		(thread.Status.Type == "" || thread.Status.Type == "idle") && reply.Model == "fake-model" &&
		reply.Approval == pinnedCreateApproval && reply.Sandbox == pinnedCreateSandbox
}

func TestPinnedCodexFreshThreadCreateUsesBothAdmissions(t *testing.T) {
	fixture := newPinnedCodexCreateStarter(t, t.Context())
	spec := SavedThreadCreateSpec{SavedThreadResume: SavedThreadResume{
		ID: "fixture-otto-thread", Owner: "fixture-owner", Workspace: "fixture-workspace", Provider: "codex",
		CWD: fixture.directory, AccessMode: "approval-required",
	}, WorkspaceRoot: fixture.directory}
	denied := errors.New("fixture refused admission")
	for _, arm := range []struct {
		name      string
		denyAt    int32
		wantCalls int32
	}{
		{"spawn refused", 1, 1},
		{"writer refused", 2, 2},
		{"new native thread", 0, 2},
	} {
		t.Run(arm.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var calls atomic.Int32
			connection, err := fixture.Create(ctx, spec, func() error {
				if calls.Add(1) == arm.denyAt {
					return denied
				}
				return nil
			})
			if connection != nil {
				t.Cleanup(func() {
					if err := connection.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			if calls.Load() != arm.wantCalls {
				t.Fatalf("admission checks = %d, want %d", calls.Load(), arm.wantCalls)
			}
			if arm.denyAt != 0 {
				if connection != nil || !errors.Is(err, denied) {
					t.Fatalf("refused admission returned a connection or lost its error: %v", err)
				}
				return
			}
			if err != nil || connection == nil || !strings.HasPrefix(connection.NativeThreadID(), "fake-th-") {
				t.Fatalf("fresh Create did not acknowledge its private native thread: %v", err)
			}
		})
	}
}
