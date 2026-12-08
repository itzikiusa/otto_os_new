package product

import (
	"context"
	"errors"
	"otto/internal/memory"
	"otto/internal/productrepo"
	"otto/internal/state"
	"strings"
)

// ProductMemory borrows the actual shared Memory service. The host owns its
// Close; this facade never creates another store, index, cache or access worker.
type ProductMemory struct{ memory *memory.Service }

func NewProductMemory(mem *memory.Service) (*ProductMemory, error) {
	if mem == nil {
		return nil, errors.New("product memory requires actual shared memory service")
	}
	return &ProductMemory{mem}, nil
}
func (p *ProductMemory) UsesMemory(mem *memory.Service) bool {
	return p != nil && p.memory == mem && mem != nil
}
func (p *ProductMemory) IngestStory(ctx context.Context, repo *productrepo.Repository, workspace, story, by string) (int, error) {
	items := []memory.NewMemory{}
	questions, e := repo.ListQuestions(ctx, story)
	if e != nil {
		return 0, e
	}
	for _, q := range questions {
		if m := MemoryFromAnsweredQuestion(story, q); m != nil {
			items = append(items, *m)
		}
	}
	// Source intentionally lists all active learnings globally, without a new
	// workspace filter. Save still submits candidates into the requested scope.
	learnings, e := repo.ListLearnings(ctx, true)
	if e != nil {
		return 0, e
	}
	for _, l := range learnings {
		items = append(items, MemoryFromLearning(l))
	}
	analyses, e := repo.ListAnalyses(ctx, story)
	if e != nil {
		return 0, e
	}
	for _, a := range analyses {
		if strings.TrimSpace(a.Summary) != "" {
			items = append(items, MemoriesFromAnalysisSummary(story, a)...)
			break
		}
	}
	// The pinned source ListVersions returns slim rows with empty BodyMD.
	// Retain its resulting no-version-recap behavior; do not silently fetch a
	// full GetVersion here despite the facade comment promising a recap.
	versions, e := repo.ListVersions(ctx, story)
	if e != nil {
		return 0, e
	}
	var newest *productrepo.ProductStoryVersion
	for _, v := range versions {
		if newest == nil || v.VersionNo >= newest.VersionNo {
			copy := v
			newest = &copy
		}
	}
	if newest != nil {
		if m := MemoryFromVersion(story, *newest); m != nil {
			items = append(items, *m)
		}
	}
	n := len(items)
	if _, e = p.memory.Save(ctx, workspace, by, items); e != nil {
		return 0, e
	}
	return n, nil
}
func (p *ProductMemory) RecallBrief(ctx context.Context, workspace, story string, focus *string) (memory.RecallBrief, error) {
	return p.memory.RecallBrief(ctx, workspace, story, memory.RecallOpts{Focus: focus, TokenBudget: 4000, Kinds: []string{}, Viewer: nil})
}

// UsesStore rejects a memory destination outside the authenticated HTTP
// repository's state authority. The existing service remains borrowed.
func (p *ProductMemory) UsesStore(store *state.Store) bool {
	return p != nil && p.memory != nil && p.memory.UsesStore(store)
}
