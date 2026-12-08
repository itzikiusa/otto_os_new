package proof

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSourceFiveThousandPacksIndexedPageAndScopedSummaryWithinBudget(t *testing.T) {
	s, store, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	_, e := store.Writer.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i<4999) INSERT INTO proof_packs(id,workspace_id,work_item_kind,work_item_id,title,created_by,created_at,updated_at) SELECT printf('p%05d',i),'ws','session',printf('s%05d',i),'t','u',strftime('%Y-%m-%dT%H:%M:%SZ',1767225600+i,'unixepoch'),strftime('%Y-%m-%dT%H:%M:%SZ',1767225600+i,'unixepoch') FROM n`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.ExecContext(ctx, `INSERT INTO proof_artifacts(id,proof_pack_id,workspace_id,kind,title,content_ref,status,created_by,created_at,updated_at) SELECT 'a'||id,id,'ws','diff','diff','x','info','u',created_at,created_at FROM proof_packs`)
	if e != nil {
		t.Fatal(e)
	}
	plan, e := store.Reader.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT p.* FROM json_each(?2) AS j CROSS JOIN proof_packs p ON p.work_item_kind=?1 AND p.work_item_id=j.value WHERE +p.workspace_id=?3`, "session", `["s00001"]`, "ws")
	if e != nil {
		t.Fatal(e)
	}
	indexed := false
	for plan.Next() {
		var a, b, c int
		var detail string
		if e = plan.Scan(&a, &b, &c, &detail); e != nil {
			t.Fatal(e)
		}
		indexed = indexed || strings.Contains(detail, "idx_proof_packs_workitem")
	}
	if e = plan.Close(); e != nil {
		t.Fatal(e)
	}
	if !indexed {
		t.Fatal("source unique work-item index not used")
	}
	limit := uint32(100)
	if _, _, e = r.ListPacksPage(ctx, "ws", PackFilter{Limit: &limit}); e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	page, next, e := r.ListPacksPage(ctx, "ws", PackFilter{Limit: &limit})
	pageTime := time.Since(start)
	if e != nil || len(page) != 100 || next == nil {
		t.Fatal(len(page), next, e)
	}
	items := []WorkItemRef{}
	for i := 0; i < 200; i++ {
		items = append(items, WorkItemRef{"session", fmt.Sprintf("s%05d", i*25)})
	}
	items = append(items, WorkItemRef{"session", "not-a-session"})
	start = time.Now()
	packs, e := r.ListPacksForWorkItems(ctx, "ws", items)
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for _, p := range packs {
		ids = append(ids, p.ID)
	}
	arts, e := r.ArtifactsMetaForPacks(ctx, ids)
	if e != nil {
		t.Fatal(e)
	}
	summaryTime := time.Since(start)
	count := 0
	for _, group := range arts {
		count += len(group)
	}
	if len(packs) != 200 || count != 200 {
		t.Fatal("scoped rows differ from real filter", len(packs), count)
	}
	other, e := r.ListPacksForWorkItems(ctx, "other-ws", items)
	if e != nil || len(other) != 0 {
		t.Fatal("workspace leaked", len(other), e)
	}
	t.Logf("source proof5k first_page_ms=%.3f scoped_summary200_ms=%.3f", float64(pageTime)/float64(time.Millisecond), float64(summaryTime)/float64(time.Millisecond))
	if pageTime >= 50*time.Millisecond || summaryTime >= 50*time.Millisecond {
		t.Fatal("source50ms budget exceeded", pageTime, summaryTime)
	}
}
