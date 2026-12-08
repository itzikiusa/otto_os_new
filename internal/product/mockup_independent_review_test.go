package product

import (
	"context"
	"testing"
)

func TestReviewMockupInvalidValueMetadataCannotSelectResumeSession(t *testing.T) {
	for _, raw := range []string{`{"assist_session_id":"retained","bad":1e999}`, `{"assist_session_id":"retained","bad":"\ud800"}`} {
		t.Run(raw, func(t *testing.T) {
			m, f := mockupFixture(t)
			ctx := context.Background()
			a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
			if e != nil {
				t.Fatal(e)
			}
			a, e = m.options.Media.PublishContent(ctx, a, []byte("<p>old</p>"), true, &raw)
			if e != nil {
				t.Fatal(e)
			}
			_, _, _, _, sid, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{MockupID: &a.ID})
			if e != nil {
				t.Fatal(e)
			}
			if sid != nil {
				t.Fatalf("source serde_json::Value parse must fall back to null for invalid metadata; got resume=%q", *sid)
			}
		})
	}
}
