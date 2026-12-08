package gitservice

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/gitcmd"
	"path/filepath"
	"strings"
	"testing"
)

func stashFixture(t *testing.T) (*LocalGit, string, []string) {
	g, root := fixture(t)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "base")
	shas := []string{}
	for _, value := range []string{"oldest", "middle", "newest"} {
		writeFixture(t, root, "file", value)
		fixtureGit(t, root, "add", ".")
		fixtureGit(t, root, "stash", "push", "-m", value)
		shas = append(shas, fixtureGit(t, root, "rev-parse", "refs/stash"))
	}
	return g, root, shas
}
func TestIdentityStashDropKeepsOtherEntriesAndHandlesPackedSingleton(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	ctx := context.Background()
	for _, index := range []int{1, 2, 0} {
		if _, err := g.StashDrop(ctx, shas[index]); err != nil {
			t.Fatal(err)
		}
		list, err := g.StashList(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range list {
			if row.SHA == shas[index] {
				t.Fatal("selected retained")
			}
		}
		if len(list) == 1 {
			fixtureGit(t, root, "pack-refs", "--all")
			fixtureGit(t, root, "config", "--unset", "user.name")
			fixtureGit(t, root, "config", "--unset", "user.email")
		}
	}
	if got := fixtureGit(t, root, "for-each-ref", "--format=%(refname)", "refs/otto/stash-drop/"); got != "" {
		t.Fatalf("recovery pins leaked=%s", got)
	}
}
func TestIdentityStashDropRespectsNativeRefLockAndStaleSelection(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	lock := filepath.Join(root, ".git", "refs", "stash.lock")
	if err := os.WriteFile(lock, []byte("external writer"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := g.StashDrop(context.Background(), shas[1])
	errorKind(t, err, core.Conflict)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	_, err = g.StashDrop(context.Background(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	errorKind(t, err, core.Conflict)
	if list, err := g.StashList(context.Background()); err != nil || len(list) != 3 {
		t.Fatalf("list=%v err=%v", list, err)
	}
}

func TestIdentityStashJournalRepairsTargetAndPreservesLaterExternalState(t *testing.T) {
	t.Parallel()
	for _, later := range []string{"none", "push", "clear"} {
		t.Run(later, func(t *testing.T) {
			g, root, shas := stashFixture(t)
			ctx := context.Background()
			common, err := g.stashCommon(ctx)
			if err != nil {
				t.Fatal(err)
			}
			before, err := readStashLog(common)
			if err != nil {
				t.Fatal(err)
			}
			after := append([]stashEntry{}, before[1:]...)
			operation := core.NewID()
			journal := stashJournal{Version: 1, Operation: operation, OldTarget: before[0].New, Before: before, After: after, Pins: [][2]string{{"refs/otto/stash-drop/" + operation + "/0", shas[2]}}}
			record, err := writeStashJournal(common, journal)
			if err != nil {
				t.Fatal(err)
			}
			fixtureGit(t, root, "update-ref", journal.Pins[0][0], journal.Pins[0][1])
			if err := os.WriteFile(filepath.Join(common, "logs", "refs", "stash"), encodeStashLog(after), 0600); err != nil {
				t.Fatal(err)
			}
			if later == "push" {
				writeFixture(t, root, "external", "newer")
				fixtureGit(t, root, "add", ".")
				fixtureGit(t, root, "stash", "push", "-m", "external")
			} else if later == "clear" {
				fixtureGit(t, root, "stash", "clear")
			}
			list, err := g.StashList(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch later {
			case "none":
				if len(list) != 2 || list[0].SHA != shas[1] {
					t.Fatal(list)
				}
			case "push":
				if len(list) != 3 || !strings.HasSuffix(list[0].Message, "external") {
					t.Fatal(list)
				}
			case "clear":
				if len(list) != 0 {
					t.Fatal(list)
				}
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatalf("journal retained: %v", err)
			}
		})
	}
}
func TestIdentityStashDuplicateRemovesOnlyNewestOccurrence(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	fixtureGit(t, root, "stash", "store", "-m", "duplicate", shas[0])
	if _, err := g.StashDrop(context.Background(), shas[0]); err != nil {
		t.Fatal(err)
	}
	list, err := g.StashList(context.Background())
	if err != nil || len(list) != 3 || list[2].SHA != shas[0] {
		t.Fatalf("list=%+v err=%v", list, err)
	}
}

func TestPreparedSingletonRejectsSameOIDABAWithoutDeletingNewArrival(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	fixtureGit(t, root, "stash", "clear")
	fixtureGit(t, root, "stash", "store", "-m", "original", shas[0])
	common, err := g.stashCommon(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before, err := readStashLog(common)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "external-arrival", "new arrival")
	fixtureGit(t, root, "add", ".")
	fixtureGit(t, root, "stash", "push", "-m", "external")
	fixtureGit(t, root, "stash", "store", "-m", "same object new arrival", shas[0])
	deleted, err := g.deleteSingletonStash(common, shas[0], before)
	if err != nil || deleted {
		t.Fatalf("deleted=%v err=%v", deleted, err)
	}
	list, err := g.StashList(context.Background())
	if err != nil || len(list) != 3 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
}
func TestStashJournalCreationFailureLeavesHistoryAndObjectsUnchanged(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	before := fixtureGit(t, root, "reflog", "show", "--format=%H:%gs", "refs/stash")
	if err := os.WriteFile(filepath.Join(root, ".git", stashJournals), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := g.StashDrop(context.Background(), shas[1])
	errorKind(t, err, core.Internal)
	if after := fixtureGit(t, root, "reflog", "show", "--format=%H:%gs", "refs/stash"); after != before {
		t.Fatal("history changed before durable record")
	}
}

func TestNativeStashLockExcludesSystemGitAcrossLinkedWorktrees(t *testing.T) {
	t.Parallel()
	g, root, _ := stashFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, root, "worktree", "add", "-b", "linked", linked)
	common, err := g.stashCommon(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	lock, err := g.lockStash(context.Background(), common)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.close()
	for _, path := range []string{root, linked} {
		cmd := gitcmd.HardenedStdCommand("update-ref", "refs/stash", "HEAD")
		gitcmd.TestHermetic(cmd)
		cmd.Dir = path
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "lock") {
			t.Fatalf("writer escaped native lock %s: %v %s", path, err, out)
		}
	}
}
func TestStashRewritePinsRemainReachableThroughActualGCAndPackedCleanup(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	common, err := g.stashCommon(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	record, _, _, err := g.rewriteStash(context.Background(), common, shas[0])
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "gc", "--prune=now")
	fixtureGit(t, root, "cat-file", "-e", shas[0])
	if err := g.cleanupStash(context.Background(), common, record); err != nil {
		t.Fatal(err)
	}
	rows, err := g.StashList(context.Background())
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if got := fixtureGit(t, root, "for-each-ref", "--format=%(refname)", "refs/otto/stash-drop/"); got != "" {
		t.Fatalf("pins=%s", got)
	}
}
func TestStashRecoveryRefReplacementIsPreservedWithJournal(t *testing.T) {
	t.Parallel()
	g, root, shas := stashFixture(t)
	common, err := g.stashCommon(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	record, _, _, err := g.rewriteStash(context.Background(), common, shas[1])
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"name":[`) {
		t.Fatalf("journal bytes not Rust compatible: %s", data)
	}
	var journal stashJournal
	if err = json.Unmarshal(data, &journal); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "update-ref", journal.Pins[0][0], "HEAD")
	err = g.cleanupStash(context.Background(), common, record)
	errorKind(t, err, core.Conflict)
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("lost journal=%v", err)
	}
	if got := fixtureGit(t, root, "rev-parse", journal.Pins[0][0]); got != fixtureGit(t, root, "rev-parse", "HEAD") {
		t.Fatal("replacement ref overwritten")
	}
}
