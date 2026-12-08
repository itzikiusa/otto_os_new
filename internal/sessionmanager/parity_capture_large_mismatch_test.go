package sessionmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParityBoundedCaptureDoesNotClaimOtherLargeMismatchingConversation(t *testing.T) {
	for _, size := range []int{100 * 1024, 4*1024*1024 + 1024} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := t.TempDir()
			cwd := "/private/parity-workspace"
			sid := "b18686aa-809b-4e56-90ff-6e533408b559"
			header, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": cwd, "session_id": sid, "originator": "codex-tui", "thread_source": "user"}})
			// This sole rollout belongs to contender B. Contender A has supplied its
			// own distinct probe; bounded parsing cannot turn B into unknown evidence.
			message, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": "bravo belongs to another conversation " + strings.Repeat("x", size)}})
			path := filepath.Join(root, "rollout-"+sid+".jsonl")
			if err := os.WriteFile(path, append(append(header, '\n'), append(message, '\n')...), 0600); err != nil {
				t.Fatal(err)
			}
			probe := "alpha belongs to this private conversation"
			got, chosen := pickCaptureRolloutContext(context.Background(), root, cwd, time.Now().Add(-time.Second), map[string]bool{}, &probe)
			if got != "" || chosen != "" {
				t.Fatalf("bounded incomplete parser claimed contender B for A: sid=%s path=%s", got, chosen)
			}
		})
	}
}

func TestParityCompleteMetadataOnlyRolloutRemainsUnknownEligible(t *testing.T) {
	root := t.TempDir()
	cwd := "/private/parity-workspace"
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	header, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": cwd, "session_id": sid, "originator": "codex-tui", "thread_source": "user"}})
	path := filepath.Join(root, "rollout-"+sid+".jsonl")
	if err := os.WriteFile(path, append(header, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	probe := "alpha belongs to this private conversation"
	got, chosen := pickCaptureRolloutContext(context.Background(), root, cwd, time.Now().Add(-time.Second), map[string]bool{}, &probe)
	if got != sid || chosen != path {
		t.Fatalf("complete metadata-only unknown lost source eligibility: got=%s %s", got, chosen)
	}
}
