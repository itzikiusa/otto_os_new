package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestArchivedHistoryKeepsPinnedFamilyAndCompactsSelectedRows(t *testing.T) {
	tail := uint64(1)
	history := historyRequest{
		TailTurns: &tail, Compact: true,
		Turns: []historyTurn{
			{ID: "latest", Ordinal: 12},
			{ID: "old", Ordinal: 3},
			{ID: "pinned", Ordinal: 8},
		},
		Items: []historyItem{
			{ID: "divider", Ordinal: 30},
			{ID: "parent", TurnID: "old", Ordinal: 15},
			{ID: "tool", ParentID: "parent", TurnID: "pinned", Ordinal: 44,
				Candidate: &settledItem{Kind: fileChange, HasDetail: true}},
			{ID: "sibling", ParentID: "parent", TurnID: "old", Ordinal: 20},
			{ID: "answer", TurnID: "latest", Ordinal: 63},
			{ID: "hidden", TurnID: "old", Ordinal: 18},
		},
		Requests: []historyRequestRef{
			{TurnID: "old"}, {TurnID: "pinned", Pending: true}, {},
		},
		Plans: []historyRequestRef{{TurnID: "old"}, {TurnID: "latest"}, {}},
	}
	page, err := history.page()
	if err != nil {
		t.Fatal(err)
	}
	if !page.KeepMetadata || page.OlderTurns != 1 || page.OldestTurn == nil || *page.OldestTurn != 8 {
		t.Fatalf("wrong page metadata: %+v", page)
	}
	if !slices.Equal(page.Turns, []int{2, 0}) || !slices.Equal(page.Requests, []int{1, 2}) || !slices.Equal(page.Plans, []int{1, 2}) {
		t.Fatalf("wrong indexed rows: %+v", page)
	}
	result := []int{}
	for _, item := range page.Items {
		result = append(result, item.Index)
	}
	if !slices.Equal(result, []int{1, 3, 0, 2, 4}) || page.Items[3].Patch == nil || page.Items[3].Patch.Kind != fileChange {
		t.Fatalf("wrong item order or patches: %+v", page.Items)
	}
}

func TestArchivedHistoryBeforeCursorRespectsLineBudgetAndOldestDivider(t *testing.T) {
	before := uint32(10)
	limit, lines := uint64(3), uint64(100)
	history := historyRequest{
		BeforeTurn: &before, LimitTurns: &limit, MaxLines: &lines, Compact: true,
		Turns: []historyTurn{{ID: "a", Ordinal: 3}, {ID: "b", Ordinal: 6}, {ID: "c", Ordinal: 10}},
		Items: []historyItem{
			{ID: "old", TurnID: "a", Ordinal: 10, Lines: 80},
			{ID: "included", TurnID: "b", Ordinal: 30, Lines: 80},
			{ID: "divider", Ordinal: 20},
			{ID: "too-new", Ordinal: 40},
			{ID: "current", TurnID: "c", Ordinal: 60},
		},
		Requests: []historyRequestRef{{TurnID: "a", Pending: true}, {TurnID: "b"}, {}},
		Plans:    []historyRequestRef{{TurnID: "a"}, {TurnID: "b"}, {}},
	}
	page, err := history.page()
	if err != nil {
		t.Fatal(err)
	}
	if page.KeepMetadata || page.OlderTurns != 1 || page.OldestTurn == nil || *page.OldestTurn != 6 {
		t.Fatalf("wrong page metadata: %+v", page)
	}
	if !slices.Equal(page.Turns, []int{1}) || !slices.Equal(page.Requests, []int{1}) || !slices.Equal(page.Plans, []int{1}) {
		t.Fatalf("wrong indexed rows: %+v", page)
	}
	if len(page.Items) != 2 || page.Items[0].Index != 2 || page.Items[1].Index != 1 {
		t.Fatalf("wrong item/divider rows: %+v", page.Items)
	}
	history.BeforeTurn = &history.Turns[0].Ordinal
	page, err = history.page()
	if err != nil || len(page.Turns) != 0 || len(page.Items) != 0 || page.OldestTurn != nil || page.KeepMetadata {
		t.Fatalf("expected an empty older page: %+v (%v)", page, err)
	}
}

func TestHydratedHistoryKeepsAnOpenItemOutsideTheRequestedTail(t *testing.T) {
	tail := uint64(1)
	history := historyRequest{
		TailTurns: &tail,
		Compact:   true,
		Turns:     []historyTurn{{ID: "old", Ordinal: 1}, {ID: "tail", Ordinal: 2}},
		Items: []historyItem{
			{ID: "open-child", TurnID: "old", Ordinal: 2, Open: true},
			{ID: "old-closed", TurnID: "old", Ordinal: 3},
			{ID: "new-item", TurnID: "tail", Ordinal: 4},
		},
	}
	page, err := history.page()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(page.Turns, []int{1}) || page.OlderTurns != 1 ||
		len(page.Items) != 2 || page.Items[0].Index != 0 || page.Items[1].Index != 2 {
		t.Fatalf("open item disappeared from the tail, or the whole older turn expanded: %+v", page)
	}
}

func TestWorkerServesArchivedHistoryEnvelope(t *testing.T) {
	var out bytes.Buffer
	input := `{"version":1,"input":{"history":{"before_turn":1,"turns":[{"id":"turn","ordinal":1}],"items":[]}}}` + "\n"
	if err := serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Version int          `json:"version"`
		Output  *historyPage `json:"output"`
		Error   string       `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Version != 1 || result.Error != "" || result.Output == nil || result.Output.Turns == nil ||
		len(result.Output.Turns) != 0 || result.Output.KeepMetadata {
		t.Fatalf("unexpected historical replay envelope: %s", out.String())
	}
}

func TestArchivedHistoryCacheKeysIncludeCursorAndSampleContext(t *testing.T) {
	var cache historyCache
	first := []byte(`{"version":1,"input":{"history":{"before_turn":3,"turns":[{"id":"first","ordinal":1},{"id":"second","ordinal":2}],"items":[]}}}` +
		strings.Repeat(" ", 4096))
	second := bytes.Replace(first, []byte(`"before_turn":3`), []byte(`"before_turn":2`), 1)
	if result := cache.process(first); result.Error != "" || len(result.Output.(historyPage).Turns) != 2 {
		t.Fatalf("first page: %+v", result)
	}
	if result := cache.process(second); result.Error != "" || len(result.Output.(historyPage).Turns) != 1 {
		t.Fatalf("second page: %+v", result)
	}
	if result := cache.process(first); result.Error != "" || len(result.Output.(historyPage).Turns) != 2 || cache.count != 2 {
		t.Fatalf("repeated page: %+v", result)
	}
	sampled := bytes.Replace(first, []byte(`"version":1`), []byte(`"version":1,"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}`), 1)
	for range 2 {
		if result := cache.process(sampled); result.Telemetry == nil || result.Telemetry.Outcome != "ok" || cache.count != 2 {
			t.Fatalf("sampled page: %+v", result)
		}
	}
}

func BenchmarkArchivedHistoryWorker(b *testing.B) {
	tail := uint64(24)
	history := historyRequest{TailTurns: &tail, Compact: true}
	for ordinal := 1; ordinal <= 200; ordinal++ {
		id := "turn-" + strconv.Itoa(ordinal)
		history.Turns = append(history.Turns, historyTurn{ID: id, Ordinal: uint32(ordinal)})
		for child := 1; child <= 8; child++ {
			history.Items = append(history.Items, historyItem{
				ID: id + "-child-" + strconv.Itoa(child), TurnID: id, Ordinal: uint32(ordinal*10 + child),
				Candidate: &settledItem{Kind: commandExecution, Input: json.RawMessage(`"echo fixture"`), HasDetail: true},
			})
		}
	}
	frame, err := json.Marshal(request{Version: 1, Input: transcript{History: &history}})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(frame)))
		for b.Loop() {
			if result := process(frame); result.Error != "" {
				b.Fatal(result.Error)
			}
		}
	})
	b.Run("exact-repeat", func(b *testing.B) {
		var cache historyCache
		if result := cache.process(frame); result.Error != "" {
			b.Fatal(result.Error)
		}
		b.ReportAllocs()
		b.SetBytes(int64(len(frame)))
		for b.Loop() {
			if result := cache.process(frame); result.Error != "" {
				b.Fatal(result.Error)
			}
		}
	})
}
