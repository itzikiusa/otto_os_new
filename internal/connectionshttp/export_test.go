package connectionshttp

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"strings"
	"testing"
	"time"
)

func TestExportProfileFreshRootAndExplicitCredentials(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	h := f.h.(*handler)
	ctx := context.Background()
	p, e := h.ExportProfile(ctx, c.ID, "root", false)
	if e != nil || p.Password != nil {
		t.Fatal(p.Password, e)
	}
	var record map[string]any
	if e = json.Unmarshal(p.Record, &record); e != nil || record["id"] != c.ID {
		t.Fatal(e)
	}
	p, e = h.ExportProfile(ctx, c.ID, "root", true)
	if e != nil || p.Password == nil || *p.Password != "private-old" {
		t.Fatal("opt-in credential unavailable", e)
	}
	for _, actor := range []string{"other", "root"} {
		if actor == "root" {
			if _, e = f.s.Writer.Exec("UPDATE users SET disabled=1 WHERE id='root'"); e != nil {
				t.Fatal(e)
			}
		}
		_, e = h.ExportProfile(ctx, c.ID, actor, true)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Forbidden || !strings.Contains(ce.Detail, "active root user") {
			t.Fatal(e)
		}
	}
}
func TestExportProfileSharesCRUDCredentialMutex(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	h := f.h.(*handler)
	h.credentials.Lock()
	done := make(chan error, 1)
	go func() { _, e := h.ExportProfile(context.Background(), c.ID, "root", true); done <- e }()
	select {
	case <-done:
		h.credentials.Unlock()
		t.Fatal("export escaped shared credential mutex")
	case <-time.After(20 * time.Millisecond):
	}
	if _, e := f.s.Writer.Exec("UPDATE users SET is_root=0 WHERE id='root'"); e != nil {
		h.credentials.Unlock()
		t.Fatal(e)
	}
	h.credentials.Unlock()
	select {
	case e := <-done:
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Forbidden {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("export did not join")
	}
}
func TestExportMissingSecretHasSanitizedConflict(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	if e := f.secret.Delete(*c.SecretRef); e != nil {
		t.Fatal(e)
	}
	_, e := f.h.(*handler).ExportProfile(context.Background(), c.ID, "root", true)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || strings.Contains(e.Error(), *c.SecretRef) {
		t.Fatal(e)
	}
}
