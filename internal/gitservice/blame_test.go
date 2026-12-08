package gitservice

import (
	"context"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestBlameLiteralDashPathRunsAndPrevious(t *testing.T) {
	g, root := fixture(t)
	writeFixture(t, root, "-notes.md", "alpha\nbeta\n")
	fixtureGit(t, root, "add", "--", "-notes.md")
	fixtureGit(t, root, "commit", "-m", "original")
	before := fixtureGit(t, root, "rev-parse", "HEAD")
	result, err := g.Blame(context.Background(), "-notes.md", "HEAD")
	if err != nil || len(result.Lines) != 1 || result.Lines[0].Count != 2 || len(result.Lines[0].Text) != 2 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	writeFixture(t, root, "-notes.md", "changed\nbeta\n")
	fixtureGit(t, root, "commit", "-am", "changed")
	result, err = g.Blame(context.Background(), "-notes.md", "HEAD")
	if err != nil || len(result.Lines) != 2 || result.Lines[0].Previous == nil || result.Lines[0].Previous.SHA != before {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	_, err = g.Blame(context.Background(), "-notes.md", "--output=forbidden")
	errorKind(t, err, core.Invalid)
}
func TestBlameSHA256CachedMetadataAndRuneCap(t *testing.T) {
	sha := strings.Repeat("a", 64)
	text := sha + " 1 1 2\nauthor Author\nauthor-time 0\nsummary summary\n\t" + strings.Repeat("é", 1002) + "\n" + sha + " 2 2\n\tsecond\n" + sha + " 3 4 1\n\tthird\n"
	rows := ParseBlame(text)
	if len(rows) != 2 || len([]rune(rows[0].Text[0])) != 1000 || rows[1].Author != "Author" || rows[0].At != "1970-01-01T00:00:00Z" {
		t.Fatalf("rows=%+v", rows)
	}
}
