package daemon

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestDecodeInstalledThreadCreateOrdinaryWire(t *testing.T) {
	value := func(s string) *string { return &s }
	for _, tc := range []struct {
		name string
		body string
		want installedThreadCreateInput
	}{
		{
			name: "rc.1 selected ordinary Codex settings",
			body: `{"provider":"codex","cwd":"/fixture/workspace","title":"Inspect the fixture","title_auto":true,"model":"fixture-model","access_mode":"approval-required","effort":"high"}`,
			want: installedThreadCreateInput{
				Provider: "codex", CWD: value("/fixture/workspace"), Title: value("Inspect the fixture"),
				Model: value("fixture-model"), AccessMode: value("approval-required"), Effort: value("high"), TitleAuto: true,
			},
		},
		{
			name: "rc.1 stock null folder and model",
			body: `{"provider":"codex","cwd":null,"title":"codex thread","model":null}`,
			want: installedThreadCreateInput{Provider: "codex", Title: value("codex thread")},
		},
		{
			name: "omitted null and blank option defaults",
			body: `{"provider":" codex ","cwd":" ","title":null,"model":" ","effort":" ","access_mode":null}`,
			want: installedThreadCreateInput{Provider: "codex"},
		},
		{
			name: "predecessor explicitly accepted effort casing",
			body: `{"provider":"codex","effort":" HIGH ","title":" fixture "}`,
			want: installedThreadCreateInput{Provider: "codex", Effort: value("HIGH"), Title: value("fixture")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/fixture", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			rec := httptest.NewRecorder()
			got, ok := decodeInstalledThreadCreate(rec, req)
			if !ok || rec.Body.Len() != 0 || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("input = %#v, ok = %v, response = %d %s", got, ok, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestDecodeInstalledThreadCreateRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body, media, detail string
		status                    int
	}{
		{"missing provider", `{}`, "", "provider is required", http.StatusBadRequest},
		{"another family", `{"provider":"pi"}`, "", "ordinary Codex", http.StatusConflict},
		{"no provider fallback", `{"provider":"custom-codex"}`, "", "ordinary Codex", http.StatusConflict},
		{"full access", `{"provider":"codex","access_mode":"full-access"}`, "", "approval-required", http.StatusConflict},
		{"auto edits", `{"provider":"codex","access_mode":"auto-accept-edits"}`, "", "approval-required", http.StatusConflict},
		{"plan as access", `{"provider":"codex","access_mode":"plan"}`, "", "approval-required", http.StatusConflict},
		{"opening plan", `{"provider":"codex","plan":true}`, "", "plan", http.StatusConflict},
		{"named account", `{"provider":"codex","account_id":"fixture-account"}`, "", "account_id", http.StatusConflict},
		{"null managed option", `{"provider":"codex","network_profile_id":null}`, "", "network_profile_id", http.StatusConflict},
		{"embedded source cannot fall back", `{"provider":"codex","source":"pr-agent"}`, "", "source", http.StatusConflict},
		{"embedded origin cannot fall back", `{"provider":"codex","origin":{"kind":"pr","id":"fixture"}}`, "", "origin", http.StatusConflict},
		{"unknown effort cannot fall back", `{"provider":"codex","effort":"max"}`, "", "reasoning effort", http.StatusConflict},
		{"model flag injection", `{"provider":"codex","model":" --fixture "}`, "", "Invalid model selection", http.StatusBadRequest},
		{"embedded nul", `{"provider":"codex","cwd":"/fixture/\u0000"}`, "", "cwd", http.StatusBadRequest},
		{"caller owner", `{"provider":"codex","owner":"fixture"}`, "", "unknown field", http.StatusUnprocessableEntity},
		{"wrong case", `{"Provider":"codex"}`, "", "unknown field", http.StatusUnprocessableEntity},
		{"duplicate decoded key", `{"provider":"codex","pr\u006fvider":"codex"}`, "", "duplicate field", http.StatusUnprocessableEntity},
		{"malformed title", `{"provider":"codex","title_auto":null}`, "", "title_auto", http.StatusUnprocessableEntity},
		{"trailing value", `{"provider":"codex"} {}`, "", "trailing characters", http.StatusBadRequest},
		{"positional array", `["codex"]`, "", "trailing characters", http.StatusBadRequest},
		{"non-json media", `{"provider":"codex"}`, "text/plain", "Content-Type", http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/fixture", strings.NewReader(tc.body))
			media := tc.media
			if media == "" {
				media = "application/json"
			}
			req.Header.Set("Content-Type", media)
			rec := httptest.NewRecorder()
			if got, ok := decodeInstalledThreadCreate(rec, req); ok || got != (installedThreadCreateInput{}) ||
				rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.detail) {
				t.Fatalf("input = %#v, ok = %v, response = %d %s, want %d containing %q",
					got, ok, rec.Code, rec.Body.String(), tc.status, tc.detail)
			}
		})
	}
}
