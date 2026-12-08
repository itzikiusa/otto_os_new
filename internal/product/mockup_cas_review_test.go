package product

import (
	"context"
	"testing"
)

func TestReviewMockupStaleAssistCannotOverwriteManualRevisionOrEmitSuccess(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, format, current, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	manual, e := m.options.Media.PublishContent(ctx, a, []byte("<p>manual wins</p>"), true, a.MetaJSON)
	if e != nil {
		t.Fatal(e)
	}
	sub := m.options.Media.options.Events.Subscribe()
	defer sub.Close()
	target := &mockupTurn{owner: m, story: f.story, att: a, format: format, current: current}
	if _, e = target.Apply(ctx, []byte("<p>stale agent</p>"), "session"); e == nil {
		t.Fatal("stale assist overwrote manual revision")
	}
	stored, e := m.options.Media.options.Repository.GetAttachment(ctx, a.ID)
	if e != nil || stored == nil || stored.StoragePath != manual.StoragePath {
		t.Fatalf("manual authority lost: %#v %v", stored, e)
	}
	body, e := m.options.Media.Read(ctx, *stored)
	if e != nil || string(body) != "<p>manual wins</p>" {
		t.Fatalf("manual bytes lost: %q %v", body, e)
	}
	if _, e = sub.TryRecv(); e == nil {
		t.Fatal("stale CAS emitted success")
	}
}
