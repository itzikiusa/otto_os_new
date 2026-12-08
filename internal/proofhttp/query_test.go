package proofhttp

import (
	"fmt"
	"otto/internal/auth"
	"otto/internal/proof"
	"reflect"
	"strings"
	"testing"
)

func TestSourceArtifactViewFlagsSQLTrimmedContent(t *testing.T) {
	makeArt := func(content string) proof.Artifact {
		return proof.Artifact{Kind: proof.ArtifactDiff, ContentRef: &content, Status: proof.ArtifactInfo, Metadata: map[string]any{}}
	}
	view := artifactView(makeArt("hello"), 5)
	if view.Preview == nil || *view.Preview != "hello" || view.Truncated {
		t.Fatal(view)
	}
	view = artifactView(makeArt("hello"), 50000)
	if !view.Truncated {
		t.Fatal(view)
	}
	view = artifactView(makeArt(strings.Repeat("x", proof.PreviewCap+1)), proof.PreviewCap+1)
	if !view.Truncated || view.ContentRef == nil || len(*view.ContentRef) > proof.PreviewCap {
		t.Fatal(view)
	}
	// Source Option<&str> defaults only when absent/non-string. An explicitly
	// empty ref_kind remains non-inline rather than manufacturing a preview.
	emptyRef := makeArt("hello")
	emptyRef.Metadata = map[string]any{"ref_kind": ""}
	view = artifactView(emptyRef, 50000)
	if view.Preview != nil || view.Truncated || view.ContentRef == nil || *view.ContentRef != "hello" {
		t.Fatal(view)
	}
}
func TestSourceCursorRoundtripAndSummaryItems(t *testing.T) {
	cursor := proof.PackCursor{UpdatedAt: "2026-10-03T12:00:00Z", ID: "01ABC"}
	got, err := decodeCursor(encodeCursor(cursor))
	if err != nil || got != cursor {
		t.Fatal(got, err)
	}
	if _, err = decodeCursor("nobar"); err == nil {
		t.Fatal("bad cursor accepted")
	}
	items, err := parseWorkItems("session:s1, goal_loop:g2,,")
	if err != nil || !reflect.DeepEqual(items, []proof.WorkItemRef{{Kind: "session", ID: "s1"}, {Kind: "goal_loop", ID: "g2"}}) {
		t.Fatal(items, err)
	}
	items, err = parseWorkItems("")
	if err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	for _, bad := range []string{"nokind", "bogus:x", "session:"} {
		if _, err = parseWorkItems(bad); err == nil {
			t.Fatal("invalid item", bad)
		}
	}
	many := []string{}
	for i := 0; i <= 1000; i++ {
		many = append(many, fmt.Sprintf("session:s%d", i))
	}
	if _, err = parseWorkItems(strings.Join(many, ",")); err == nil {
		t.Fatal("over1000 accepted")
	}
}
func TestSourceAssembleCommandsRequirePerson(t *testing.T) {
	if err := requirePersonForCommands(auth.Context{}, 1); err != nil {
		t.Fatal(err)
	}
	sid := "agent-sess"
	for _, context := range []auth.Context{{ManagedSessionID: &sid}, {MCPSessionID: &sid}, {MCPOnly: true}, {Scope: &auth.SessionScope{SessionID: sid}}} {
		if requirePersonForCommands(context, 1) == nil {
			t.Fatal("agent/share commands accepted")
		}
		if err := requirePersonForCommands(context, 0); err != nil {
			t.Fatal("diff only rejected", err)
		}
	}
}
