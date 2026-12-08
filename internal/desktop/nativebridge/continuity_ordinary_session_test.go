package nativebridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSelectedOrdinarySessionRequiresActualGoValidatedFullCopyBeforeLease(t *testing.T) {
	for _, marker := range []bool{false, true} {
		t.Run(fmt.Sprint(marker), func(t *testing.T) {
			host, c, registry, journal, _, frame, _ := continuityFixture(t, "pending")
			if err := registry.Replace([]string{"main", "w2"}); err != nil {
				t.Fatal(err)
			}
			token := strings.Repeat("c", 64)
			envelope, _ := json.Marshal(map[string]any{"generation": c.selection.Generation, "records": []map[string]string{{"storage": "localStorage", "key": "otto_token", "value": token}}})
			envSHA := sha256.Sum256(envelope)
			framed := fmt.Sprintf("otto-continuity-records-v1\x00%d:%s%d:%s%d:%s", len("localStorage"), "localStorage", len("otto_token"), "otto_token", len(token), token)
			planSHA := sha256.Sum256([]byte(framed))
			c.selection.EnvelopeJSON = string(envelope)
			c.selection.EnvelopeSHA256 = hex.EncodeToString(envSHA[:])
			c.selection.TypedPlanSHA256 = hex.EncodeToString(planSHA[:])
			var authority map[string]any
			if err := json.Unmarshal(c.selection.Authority, &authority); err != nil {
				t.Fatal(err)
			}
			authority["ids"] = map[string]any{"users": []string{"u1"}}
			if marker {
				authority["ordinary_session"] = map[string]any{"version": 1, "user_id": "u1", "source_origin": c.selection.SourceOrigin}
			}
			c.selection.Authority, _ = json.Marshal(authority)
			// This synthetic unit host has no opaque Prepared copied-profile reader.
			// Adding a JSON marker cannot manufacture the missing actual DB validation.
			response := continuityCall(host, frame, "continuity_begin", nil)
			if !marker {
				// Preserve the old no-opt-in Go behavior. No token-preservation approval is
				// minted, and the unchanged generic frontend planner still excludes it.
				if response.Error != nil {
					t.Fatal("ordinary no-opt-in continuity was tightened", *response.Error)
				}
				result := continuityObject(t, response)
				if _, present := result["ordinary_session"]; present {
					t.Fatal("default migration minted ordinary-session preservation approval")
				}
				if len(journal.events) != 1 || journal.events[0] != "begin" {
					t.Fatal("default migration journal behavior changed", journal.events)
				}
				return
			}
			if response.Error == nil {
				t.Fatal("JSON opt-in marker acquired preservation lease without validating the actual opaque Prepared copied database")
			}
			if len(journal.events) != 0 {
				t.Fatal("unvalidated explicit auth touched continuity journal before refusal", journal.events)
			}
		})
	}
}
