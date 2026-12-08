package sessionmanager

import (
	"context"
	"strings"
	"testing"
	"time"

	a "otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/events"
)

func TestRelayedActivityPersistsRealTrailWithCorrectActorAndPrivacy(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.Activity = activityrepo.New(repo.Pool())
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	// Connection lifecycle is intentionally absent, but explicit messages still
	// have source-defined user/agent attribution and workspace routing.
	m.RecordUserMessage(context.Background(), s.ID, "  User message  ")
	m.RecordAgentMessage(context.Background(), s.ID, "sending-agent", strings.Repeat("界", 205))
	m.RecordUserMessage(context.Background(), s.ID, " \n\t ")
	eventually(t, "relayed messages were not persisted", func() bool {
		rows, e := m.options.Activity.ListTrail(context.Background(), s.ID, -1)
		return e == nil && len(rows) == 2
	})
	rows, e := m.options.Activity.ListTrail(context.Background(), s.ID, -1)
	if e != nil {
		t.Fatal(e)
	}
	seenUser, seenAgent := false, false
	for _, row := range rows {
		if row.Kind != a.TrailKindPrompt || row.Level != a.TrailLevelInfo || row.WorkspaceID != ws.ID || row.Detail != nil {
			t.Fatalf("attribution=%+v", row)
		}
		switch row.Source {
		case a.TrailSourceUser:
			seenUser = row.Summary == "User message"
		case a.TrailSourceAgent:
			seenAgent = strings.HasPrefix(row.Summary, "from session sending-agent: ") && strings.HasSuffix(row.Summary, "…") && len([]rune(row.Summary)) == 201
		}
	}
	if !seenUser || !seenAgent {
		t.Fatalf("actor summaries=%+v", rows)
	}
	count := 0
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for count < 2 {
		event, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if trail, ok := event.(events.TrailAppended); ok {
			if trail.SessionID != s.ID || trail.WorkspaceID != ws.ID {
				t.Fatalf("wrong event scope=%+v", trail)
			}
			count++
		}
	}
}
