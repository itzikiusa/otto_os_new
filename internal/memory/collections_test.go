package memory

import (
	"context"
	"strings"
	"testing"
)

func TestSourceCollectionsChunkAndGraphTraversal(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	content := strings.Repeat("noise\n", 40) + "manual compliance review withdrawal amount\n"
	chunks := ChunkText("code", "wallet.go", content, 40, 8)
	if len(chunks) != 2 || chunks[0].Title != "wallet.go:1-40" || chunks[1].Title != "wallet.go:33-41" || chunks[1].SourceRef == nil || *chunks[1].SourceRef != "wallet.go#33" {
		t.Fatal(chunks)
	}
	n, e := s.IngestText(ctx, "ws", "alice", "code", "wallet.go", content)
	if e != nil || n < 1 {
		t.Fatal(n, e)
	}
	a, b, rel, certainty := "WithdrawalService", "Compliance", "calls", "extracted"
	stats, e := s.ImportGraph(ctx, "ws", "alice", "code", GraphifyGraph{Nodes: []GraphifyNode{{ID: "a", Label: &a}, {ID: "b", Label: &b}}, Edges: []GraphifyEdge{{Source: "a", Target: "b", Rel: &rel, Certainty: &certainty}, {Source: "a", Target: "absent"}}})
	if e != nil || stats.Nodes != 2 || stats.Edges != 1 {
		t.Fatal(stats, e)
	}
	q := "WithdrawalService"
	hits, e := s.Search(ctx, "ws", MemoryQuery{Text: &q, Mode: Hybrid, K: 3})
	if e != nil || len(hits) == 0 {
		t.Fatal(hits, e)
	}
	links, neighbors, e := s.EntityGraphVisible(ctx, "ws", hits[0].Memory.ID, nil)
	if e != nil || len(links) != 1 || links[0].Rel != "calls" || links[0].Certainty == nil || *links[0].Certainty != "extracted" || len(neighbors) != 1 || neighbors[0].Title != "Compliance" {
		t.Fatal(links, neighbors, e)
	}
	graph, e := s.GraphVisible(ctx, "ws", nil, nil)
	if e != nil || len(graph.Nodes) != 4 || len(graph.Edges) != 1 {
		t.Fatal(graph, e)
	}
}
