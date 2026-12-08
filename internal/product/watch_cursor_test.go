package product

import (
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceWatchCursorRoundtripHandlesSameTimestampTies(t *testing.T) {
	mk := func(id, created string) CommentInfo {
		return CommentInfo{ID: id, Author: "a", BodyMD: "b", Created: created}
	}
	batch := []CommentInfo{mk("c1", "2026-07-01T10:00:00.000+0000"), mk("c2", "2026-07-01T10:00:05.000+0000"), mk("c3", "2026-07-01T10:00:05.000+0000")}
	cursor := BuildWatchCursor(batch)
	if cursor == nil {
		t.Fatal("no cursor")
	}
	if *cursor != "2026-07-01T10:00:05.000+0000|c2,c3" {
		t.Fatal(cursor)
	}
	ts, seen := parseWatchCursor(*cursor)
	if ts != "2026-07-01T10:00:05.000+0000" {
		t.Fatal(ts)
	}
	if !seen["c2"] || !seen["c3"] {
		t.Fatal(seen)
	}
	tie := mk("c4", "2026-07-01T10:00:05.000+0000")
	if !(issues.CmpCreated(tie.Created, ts) > 0 || issues.CmpCreated(tie.Created, ts) == 0 && !seen[tie.ID]) {
		t.Fatal(tie)
	}
	dup := mk("c3", "2026-07-01T10:00:05.000+0000")
	if issues.CmpCreated(dup.Created, ts) > 0 || issues.CmpCreated(dup.Created, ts) == 0 && !seen[dup.ID] {
		t.Fatal(dup)
	}
	ts, seen = parseWatchCursor("2026-06-01T00:00:00.000+0000")
	if ts != "2026-06-01T00:00:00.000+0000" {
		t.Fatal(ts)
	}
	if len(seen) != 0 {
		t.Fatal(seen)
	}
	if BuildWatchCursor(nil) != nil {
		t.Fatal("empty cursor")
	}
}
func TestSourceWatchCursorTakesNewestInstantAcrossDSTSwitch(t *testing.T) {
	cursor := BuildWatchCursor([]CommentInfo{{ID: "before", Created: "2026-10-25T02:50:00.000+0300"}, {ID: "after", Created: "2026-10-25T02:20:00.000+0200"}})
	if cursor == nil || *cursor != "2026-10-25T02:20:00.000+0200|after" {
		t.Fatal(cursor)
	}
}
func TestSourceSuccessiveWatchBatchesKeepAllSeenTies(t *testing.T) {
	a := CommentInfo{ID: "A", Author: "PO", BodyMD: "answer", Created: "2026-10-18T10:00:00Z"}
	b := a
	b.ID = "B"
	first := AdvanceWatchCursor(nil, []CommentInfo{a})
	next := AdvanceWatchCursor(first, []CommentInfo{b})
	if next == nil {
		t.Fatal("no cursor")
	}
	ts, seen := parseWatchCursor(*next)
	if ts != a.Created {
		t.Fatal(ts)
	}
	if !seen["A"] || !seen["B"] {
		t.Fatal(seen)
	}
	remaining := []CommentInfo{}
	for _, c := range []CommentInfo{a, b} {
		if !seen[c.ID] {
			remaining = append(remaining, c)
		}
	}
	if len(remaining) != 0 {
		t.Fatal(remaining)
	}
	newer := a
	newer.ID = "C"
	newer.Created = "2026-10-18T10:00:01Z"
	result := AdvanceWatchCursor(next, []CommentInfo{newer})
	if result == nil || *result != "2026-10-18T10:00:01Z|C" {
		t.Fatal(result)
	}
}
func TestSourceBuildQuestionsCommentFormatsCorrectly(t *testing.T) {
	body := buildQuestionsComment([]productrepo.ProductQuestion{{Text: "What is the acceptance criteria?"}, {Text: "Who is the target user?"}})
	if !strings.Contains(body, "Clarifying questions from Otto:") {
		t.Fatal(body)
	}
	if !strings.Contains(body, "1. What is the acceptance criteria?") {
		t.Fatal(body)
	}
	if !strings.Contains(body, "2. Who is the target user?") {
		t.Fatal(body)
	}
	if strings.Index(body, "1.") >= strings.Index(body, "2.") {
		t.Fatal(body)
	}
}
func TestWatchCursorPreservesOlderAcknowledgementAndInputTieOrder(t *testing.T) {
	old := "2026-10-18T10:00:01Z|Z"
	p := AdvanceWatchCursor(&old, []CommentInfo{{ID: "B", Created: "2026-10-18T10:00:00Z"}})
	if p == nil || *p != old {
		t.Fatal(p)
	}
	raw := BuildWatchCursor([]CommentInfo{{ID: "Z", Created: "2026-10-18T10:00:01Z"}, {ID: "A", Created: "2026-10-18T10:00:01Z"}, {ID: "A", Created: "2026-10-18T10:00:01Z"}})
	if raw == nil || *raw != "2026-10-18T10:00:01Z|Z,A,A" {
		t.Fatal(raw)
	}
	merged := AdvanceWatchCursor(&old, []CommentInfo{{ID: "A", Created: "2026-10-18T10:00:01Z"}})
	if merged == nil || *merged != "2026-10-18T10:00:01Z|A,Z" {
		t.Fatal(merged)
	}
	if AdvanceWatchCursor(&old, nil) != nil {
		t.Fatal("empty batch advanced")
	}
}
