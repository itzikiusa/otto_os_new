package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/notifications"
	"testing"
)

func TestIntegratedNotificationsMountedPersistenceAndAuth(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	status(t, call(t, f.app.handler, "GET", "/api/v1/notifications", "", "", nil), 401)
	owner, token := seedAccount(t, f, "mounted-notice-root", true)
	repo, err := notifications.New(f.store)
	if err != nil {
		t.Fatal(err)
	}
	notice, err := repo.Create(context.Background(), notifications.NewNotice{Kind: events.NoticeKindSystem, Severity: events.NoticeSeverityInfo, Title: "Owned mounted notice", Body: "Private integration fixture", UserID: &owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/notifications", "", token, nil)
	status(t, w, 200)
	var rows []notifications.Notice
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ID != notice.ID || rows[0].Read {
		t.Fatal(w.Body.String(), err)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/notifications/"+notice.ID+"/read", "", token, nil), 204)
	stored, err := repo.Get(context.Background(), notice.ID)
	if err != nil || !stored.Read {
		t.Fatal(stored, err)
	}
	_, member := seedAccount(t, f, "mounted-notice-member", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/notifications/settings", "", member, nil), 200)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/notifications/settings", `{"expiry_threshold_days":3,"native_enabled":true,"session_events":true}`, member, nil), 403)
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/notifications/"+notice.ID, "", token, nil), 204)
	w = call(t, f.app.handler, "GET", "/api/v1/notifications", "", token, nil)
	status(t, w, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 0 {
		t.Fatal(w.Body.String(), err)
	}
}
