package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const sourceWalletGo = `
package wallet

// WithdrawalService handles payouts.
func (s *WithdrawalService) Withdraw(ctx context.Context, amount int64) error {
    if amount > 200000 {
        return ErrManualReviewRequired // amounts over 2000.00 need compliance review
    }
    return s.process(ctx, amount)
}

func (s *WithdrawalService) process(ctx context.Context, amount int64) error {
    // debit ledger, emit settlement webhook
    return nil
}
`

func collectionSourceAssert(t *testing.T, ok bool, label string) {
	t.Helper()
	if !ok {
		t.Fatal(label)
	}
}
func TestSourceCollectionsCodeChunksAreSearchable(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		body := fmt.Sprintf("// file %d\nfunc helper%d() { log.Print(\"noise %d\") }\n", i, i, i)
		if _, e := s.IngestText(ctx, "ws", "alice", "code", fmt.Sprintf("noise_%d.go", i), body); e != nil {
			t.Fatal(e)
		}
	}
	n, e := s.IngestText(ctx, "ws", "alice", "code", "wallet/withdrawal.go", sourceWalletGo)
	if e != nil {
		t.Fatal(e)
	}
	collectionSourceAssert(t, n >= 1, "at least one chunk")
	text, collection := "manual compliance review withdrawal amount", "code"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &text, Collection: &collection, Mode: Hybrid, K: 3})
	if e != nil {
		t.Fatal(e)
	}
	found, allCollection, allChunk := false, true, true
	for _, h := range hits {
		found = found || strings.Contains(h.Memory.Body, "ManualReviewRequired")
		allCollection = allCollection && h.Memory.Collection == "code"
		allChunk = allChunk && h.Memory.RecordType == "chunk"
	}
	collectionSourceAssert(t, found, "find withdrawal review chunk")
	collectionSourceAssert(t, allCollection, "code collection")
	collectionSourceAssert(t, allChunk, "chunk record type")
}
func TestSourceCollectionsGraphifyImportBuildsTraversableGraph(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	labelA, labelB, kindA, kindB, summaryA, summaryB, file, rel, certainty := "WithdrawalService", "Compliance", "service", "service", "Handles payouts and compliance review", "Reviews large withdrawals", "wallet/withdrawal.go", "calls", "extracted"
	g := GraphifyGraph{Nodes: []GraphifyNode{{ID: "withdrawal_service", Label: &labelA, Kind: &kindA, Summary: &summaryA, File: &file}, {ID: "compliance", Label: &labelB, Kind: &kindB, Summary: &summaryB}}, Edges: []GraphifyEdge{{Source: "withdrawal_service", Target: "compliance", Rel: &rel, Certainty: &certainty}}}
	stats, e := s.ImportGraph(ctx, "ws", "alice", "code", g)
	if e != nil {
		t.Fatal(e)
	}
	collectionSourceAssert(t, stats.Nodes == 2, "two nodes")
	collectionSourceAssert(t, stats.Edges == 1, "one edge")
	text := "WithdrawalService payouts"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &text, Mode: Hybrid, K: 3})
	if e != nil {
		t.Fatal(e)
	}
	var entity *Memory
	for _, h := range hits {
		if h.Memory.Kind == "entity" {
			m := h.Memory
			entity = &m
			break
		}
	}
	if entity == nil {
		t.Fatal("imported entity searchable")
	}
	links, neighbors, e := s.EntityGraphVisible(ctx, "ws", entity.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	collectionSourceAssert(t, len(links) == 1, "one neighborhood edge")
	collectionSourceAssert(t, links[0].Rel == "calls", "calls relation")
	collectionSourceAssert(t, links[0].Certainty != nil && *links[0].Certainty == "extracted", "certainty")
	found := false
	for _, m := range neighbors {
		found = found || m.Title == "Compliance"
	}
	collectionSourceAssert(t, found, "reach Compliance entity")
}
