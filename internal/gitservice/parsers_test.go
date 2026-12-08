package gitservice

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceUnicodeRefGuards(t *testing.T) {
	for _, value := range []string{"range:a\u00a0b..c", "range:a..b\u2003c", "commit:\u2003--output=forbidden"} {
		_, err := ParseDiffTarget(value)
		errorKind(t, err, core.Invalid)
	}
}
func TestSourceLogParserMalformedRecordAndTimestampFallback(t *testing.T) {
	_, err := ParseLog("bad\x1frecord")
	errorKind(t, err, core.Internal)
	records, err := ParseLog("sha\x1fshort\x1fAuthor\x1f2026-01-02T03:04:05+odd\x1fsubject\x1f\x1fmain,origin/main\x1e")
	if err != nil || len(records) != 1 {
		t.Fatalf("records=%+v err=%v", records, err)
	}
	if !records[0].Date.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || len(records[0].Refs) != 2 {
		t.Fatalf("record=%+v", records[0])
	}
}
func TestExistingRelativeRepoPathCanonicalizesLikeSource(t *testing.T) {
	store, _, workspace := storeFixture(t)
	base := t.TempDir()
	t.Chdir(base)
	if err := os.Mkdir("repo", 0700); err != nil {
		t.Fatal(err)
	}
	repo, err := store.CreateRepo(context.Background(), NewRepo{WorkspaceID: workspace, Name: "relative", Path: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if repo.Path != filepath.Join(base, "repo") {
		t.Fatalf("path=%q", repo.Path)
	}
}

func TestGitDisplayUsesRustLossyUTF8SequenceBoundaries(t *testing.T) {
	for _, test := range []struct{ raw, want string }{{`"\377\377"`, "��"}, {`"\342\202"`, "�"}, {`"\355\240\200"`, "���"}} {
		if got := unquoteGit(test.raw); got != test.want {
			t.Fatalf("%s got=%q want=%q", test.raw, got, test.want)
		}
	}
}
