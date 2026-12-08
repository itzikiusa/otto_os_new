package mcprepo

import (
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/mcp"
	"sync"
	"sync/atomic"
	"testing"
)

func approvalInput(kind string) mcp.NewApproval {
	return mcp.NewApproval{WorkspaceID: ptr("ws"), Kind: "tool_call", ServerID: ptr("server"), ServerName: ptr("fixture"), Tool: ptr("delete_thing"), Title: "synthetic approval", ArgsRedactedJSON: "{}", ArgsHash: ptr("HASH_A"), RiskLabel: ptr("dangerous"), RequestedBy: ptr("owner"), RequestedByKind: &kind}
}
func createApproval(t *testing.T, repo *Approvals, kind string) mcp.ApprovalRow {
	t.Helper()
	value, err := repo.Create(bg, approvalInput(kind))
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func TestSourceRequesterMayDecideTheirOwnAgentsCard(t *testing.T) {
	repo := NewApprovals(fixture(t))
	for _, kind := range []string{"mcp_server", "gateway", "agent"} {
		card := createApproval(t, repo, kind)
		if !card.RequesterMayDecide() {
			t.Fatal(kind)
		}
		decided, err := repo.Decide(bg, card.ID, true, "owner", nil)
		if err != nil || decided.Status != "approved" || decided.DecidedBy == nil || *decided.DecidedBy != "owner" {
			t.Fatal(decided, err)
		}
	}
	for _, kind := range []string{"ui", "something_else", "agent_readonly", ""} {
		card := createApproval(t, repo, kind)
		if card.RequesterMayDecide() {
			t.Fatal(kind)
		}
		if _, err := repo.Decide(bg, card.ID, true, "owner", nil); err == nil {
			t.Fatal("direct/unknown requester self-approved")
		}
		if decided, err := repo.Decide(bg, card.ID, false, "reviewer", nil); err != nil || decided.Status != "denied" {
			t.Fatal(decided, err)
		}
	}
	input := approvalInput("ui")
	input.RequestedByKind = nil
	card, err := repo.Create(bg, input)
	if err != nil {
		t.Fatal(err)
	}
	if card.RequesterMayDecide() {
		t.Fatal("missing kind self-approval")
	}
}
func TestSourceApprovalConcurrentDecisionAndConsumptionOneWinner(t *testing.T) {
	repo := NewApprovals(fixture(t))
	card := createApproval(t, repo, "ui")
	type result struct {
		card mcp.ApprovalRow
		err  error
	}
	done := make(chan result, 2)
	for _, yes := range []bool{true, false} {
		go func() {
			value, err := repo.Decide(bg, card.ID, yes, "reviewer", ptr("fixture"))
			done <- result{value, err}
		}()
	}
	first, second := <-done, <-done
	if (first.err == nil) == (second.err == nil) {
		t.Fatal("decision did not have exactly one winner")
	}
	winner := first
	if winner.err != nil {
		winner = second
	}
	saved, err := repo.Get(bg, card.ID)
	if err != nil || saved.Status != winner.card.Status {
		t.Fatal(saved, err)
	}
	approved := createApproval(t, repo, "agent")
	if _, err := repo.Decide(bg, approved.ID, true, "owner", nil); err != nil {
		t.Fatal(err)
	}
	var consumed atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := repo.Consume(bg, approved.ID)
			if err != nil {
				t.Error(err)
			}
			if ok {
				consumed.Add(1)
			}
		}()
	}
	wg.Wait()
	if consumed.Load() != 1 {
		t.Fatal("approval consumed more than once", consumed.Load())
	}
}
func TestSourceApprovalHashRequesterWorkspaceServerSessionBinding(t *testing.T) {
	repo := NewApprovals(fixture(t))
	input := approvalInput("ui")
	input.RequestedBySessionID = ptr("s1")
	card, err := repo.Create(bg, input)
	if err != nil {
		t.Fatal(err)
	}
	binding := ApprovalBinding{WorkspaceID: ptr("ws"), ServerID: ptr("server"), Tool: "delete_thing", ArgsHash: "HASH_A", RequestedBy: ptr("owner"), Session: &SessionConstraint{SessionID: ptr("s1")}}
	if got, err := repo.FindPending(bg, binding); err != nil || got == nil || *got != card.ID {
		t.Fatal(got, err)
	}
	if _, err := repo.Decide(bg, card.ID, true, "owner", nil); err == nil {
		t.Fatal("UI self approval")
	}
	if _, err := repo.Decide(bg, card.ID, true, "reviewer", ptr("ok")); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.FindUsable(bg, binding); err != nil || got == nil || *got != card.ID {
		t.Fatal(got, err)
	}
	variants := []ApprovalBinding{}
	changed := binding
	changed.ArgsHash = "HASH_B"
	variants = append(variants, changed)
	changed = binding
	changed.RequestedBy = ptr("other")
	variants = append(variants, changed)
	changed = binding
	changed.RequestedBy = nil
	variants = append(variants, changed)
	changed = binding
	changed.WorkspaceID = nil
	variants = append(variants, changed)
	changed = binding
	changed.ServerID = nil
	variants = append(variants, changed)
	changed = binding
	changed.Session = &SessionConstraint{SessionID: ptr("s2")}
	variants = append(variants, changed)
	changed = binding
	changed.Session = &SessionConstraint{}
	variants = append(variants, changed)
	for _, candidate := range variants {
		if got, err := repo.FindUsable(bg, candidate); err != nil || got != nil {
			t.Fatal("approval binding escaped", got, err)
		}
	}
	unscoped := binding
	unscoped.Session = nil
	if got, err := repo.FindUsable(bg, unscoped); err != nil || got == nil {
		t.Fatal("source legacy no-session-constraint changed", got, err)
	}
	if ok, err := repo.Consume(bg, card.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := repo.Consume(bg, card.ID); err != nil || ok {
		t.Fatal("consumed replay", ok, err)
	}
	if got, err := repo.FindUsable(bg, binding); err != nil || got != nil {
		t.Fatal("consumed still usable", got, err)
	}
}
func TestSourceApprovalExpiryAndListScope(t *testing.T) {
	store := fixture(t)
	repo := NewApprovals(store)
	input := approvalInput("agent")
	input.ExpiresAt = ptr("2000-01-01T00:00:00+00:00")
	card, err := repo.Create(bg, input)
	if err != nil {
		t.Fatal(err)
	}
	var domain core.Error
	if _, err := repo.Decide(bg, card.ID, true, "owner", nil); !errors.As(err, &domain) ||
		domain.Kind != core.Conflict || domain.Detail != "approval has expired" {
		t.Fatal("elapsed pending decision must report expiry", err)
	}
	expired, err := repo.Get(bg, card.ID)
	if err != nil || expired.Status != "expired" || expired.DecidedBy != nil || expired.DecidedAt != nil {
		t.Fatal("elapsed pending card was not expired without a decision", expired, err)
	}

	// Approve while live, then use a fixed past expiry to check the Consume gate.
	approved := createApproval(t, repo, "agent")
	if _, err := repo.Decide(bg, approved.ID, true, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Writer.ExecContext(bg, `UPDATE mcp_approvals SET expires_at=? WHERE id=?`, *input.ExpiresAt, approved.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Consume(bg, approved.ID); err != nil || ok {
		t.Fatal("elapsed approved card consumed", ok, err)
	}
	pending, err := repo.Create(bg, input)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := repo.ExpireStale(bg); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	pending, err = repo.Get(bg, pending.ID)
	if err != nil || pending.Status != "expired" {
		t.Fatal(pending, err)
	}
	global := approvalInput("agent")
	global.WorkspaceID = nil
	global.ServerID = nil
	if _, err := repo.Create(bg, global); err != nil {
		t.Fatal(err)
	}
	empty := []string{}
	if rows, err := repo.List(bg, &empty, nil, 200); err != nil || len(rows) != 0 {
		t.Fatal("empty workspace scope exposed global", rows, err)
	}
	other := []string{"other"}
	if rows, err := repo.List(bg, &other, ptr("pending"), 200); err != nil || len(rows) != 1 || rows[0].WorkspaceID != nil {
		t.Fatal(rows, err)
	}
	rows, err := repo.GetMany(bg, []string{card.ID, "missing"})
	if err != nil || len(rows) != 1 || rows[0].ID != card.ID {
		t.Fatal(rows, err)
	}
	if _, err := repo.Decide(bg, approved.ID, true, "reviewer", nil); !errors.As(err, &domain) ||
		domain.Kind != core.Conflict || domain.Detail != "approval is already approved" {
		t.Fatal("already decided conflict lost", err)
	}
}

func TestSourceApprovalChangesReachFirstInstalledHook(t *testing.T) {
	var mu sync.Mutex
	events := []mcp.ApprovalChange{}
	var ignored atomic.Int32
	SetApprovalChangeHook(func(change mcp.ApprovalChange) { mu.Lock(); events = append(events, change); mu.Unlock() })
	SetApprovalChangeHook(func(mcp.ApprovalChange) { ignored.Add(1) })
	repo := NewApprovals(fixture(t))
	card := createApproval(t, repo, "agent")
	if _, err := repo.Decide(bg, card.ID, true, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Consume(bg, card.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	input := approvalInput("agent")
	input.ExpiresAt = ptr("2000-01-01T00:00:00+00:00")
	if _, err := repo.Create(bg, input); err != nil {
		t.Fatal(err)
	}
	if n, err := repo.ExpireStale(bg); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 5 || events[0].Status != "pending" || events[1].Status != "approved" || events[2].Status != "consumed" || events[2].WorkspaceID != nil || events[4].Status != "expired" || events[4].ApprovalID != nil || ignored.Load() != 0 {
		t.Fatal(events, "laterhook", ignored.Load())
	}
}

func TestSourceApprovalCountAggregationHasNoListCap(t *testing.T) {
	repo := NewApprovals(fixture(t))
	for i := range 201 {
		input := approvalInput("agent")
		input.Tool = ptr(fmt.Sprintf("fixture-%03d", i))
		if _, err := repo.Create(bg, input); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := repo.CountByServerTool(bg, nil, ptr("pending"))
	if err != nil || len(rows) != 201 {
		t.Fatal("count query inherited list cap", len(rows), err)
	}
	var total int64
	for _, row := range rows {
		total += row.Count
	}
	if total != 201 {
		t.Fatal(total)
	}
	empty := []string{}
	if rows, err := repo.CountByServerTool(bg, &empty, nil); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
