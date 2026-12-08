package personalagentsrepo

import (
	"context"
	"strings"
	"testing"
)

func TestSourceAutonomyIgnoresDeepUnusedFieldsWithoutGoValuePrevalidation(t *testing.T) {
	s, r := privateRepo(t)
	a := newTestAgent(t, r)
	ignored := strings.Repeat("[", 12000) + "0" + strings.Repeat("]", 12000)
	for _, raw := range []string{`{"proactive":{"enabled":true,"unused":` + ignored + `}}`, `{"proactive":{"enabled":true},"goals":[{"id":"g","enabled":true,"unused":` + ignored + `}],"rules":[{"id":"r","enforce":{"kind":"deny","unused":` + ignored + `}}]}`} {
		if _, e := s.Writer.Exec(`INSERT INTO personal_agent_autonomy(agent_id,config_json,updated_at)VALUES(?,?,'now') ON CONFLICT(agent_id) DO UPDATE SET config_json=excluded.config_json`, a.ID, raw); e != nil {
			t.Fatal(e)
		}
		invalidateAutonomy(s, a.ID)
		cfg, e := r.Autonomy(context.Background(), a.ID)
		if e != nil || !cfg.Proactive.Enabled {
			t.Fatal("source IgnoredAny was prevalidated as Go Value", cfg, e)
		}
	}
}
