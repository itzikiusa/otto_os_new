package daemon

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"otto/internal/core"
	"otto/internal/httpjson"
)

// installedThreadCreateInput holds client picks. The trusted host resolves
// omitted defaults, workspace scope and provider preparation before admission.
type installedThreadCreateInput struct {
	Provider                              string
	CWD, Title, Model, Effort, AccessMode *string
	TitleAuto                             bool
}

var installedThreadCreateSchema = httpjson.Schema{
	Name:           "CreateRuntimeSessionBody",
	DenyUnknown:    true,
	SequenceFields: []httpjson.Field{},
	Fields: []httpjson.Field{
		{Name: "provider", Kind: httpjson.String, Nullable: true},
		{Name: "cwd", Kind: httpjson.String, Nullable: true},
		{Name: "title", Kind: httpjson.String, Nullable: true},
		{Name: "title_auto", Kind: httpjson.Bool},
		{Name: "model", Kind: httpjson.String, Nullable: true},
		{Name: "effort", Kind: httpjson.String, Nullable: true},
		{Name: "access_mode", Kind: httpjson.String, Nullable: true},
		{Name: "account_id", Kind: httpjson.Value, Nullable: true},
		{Name: "network_profile_id", Kind: httpjson.Value, Nullable: true},
		{Name: "source", Kind: httpjson.Value, Nullable: true},
		{Name: "origin", Kind: httpjson.Value, Nullable: true},
		{Name: "plan", Kind: httpjson.Value, Nullable: true},
	},
}

func decodeInstalledThreadCreate(w http.ResponseWriter, r *http.Request) (installedThreadCreateInput, bool) {
	fields, ok := httpjson.Decode(w, r, installedThreadCreateSchema)
	if !ok {
		return installedThreadCreateInput{}, false
	}
	input, err := installedThreadCreateFields(fields)
	if err != nil {
		WriteProblem(w, err)
		return installedThreadCreateInput{}, false
	}
	return input, true
}

func installedThreadCreateFields(fields map[string]json.RawMessage) (installedThreadCreateInput, error) {
	// The installed rc.1 client retries a 400 or 422 about embedded
	// fields or effort with those settings removed. Refuse unsupported
	// options as conflicts so that retry cannot downgrade a launch.
	for _, field := range []string{"account_id", "network_profile_id", "source", "origin", "plan"} {
		if _, supplied := fields[field]; supplied {
			return installedThreadCreateInput{}, core.Error{Kind: core.Conflict, Detail: field + " is unavailable for installed Thread creation"}
		}
	}
	provider := installedThreadCreateText(fields, "provider")
	if provider == nil {
		return installedThreadCreateInput{}, core.Error{Kind: core.Invalid, Detail: "provider is required"}
	}
	if *provider != "codex" {
		return installedThreadCreateInput{}, core.Error{Kind: core.Conflict, Detail: "installed Thread creation requires ordinary Codex"}
	}

	input := installedThreadCreateInput{
		Provider:   *provider,
		CWD:        installedThreadCreateText(fields, "cwd"),
		Title:      installedThreadCreateText(fields, "title"),
		Model:      installedThreadCreateText(fields, "model"),
		Effort:     installedThreadCreateText(fields, "effort"),
		AccessMode: httpjson.StringField(fields, "access_mode"),
	}
	if titleAuto := httpjson.BoolField(fields, "title_auto"); titleAuto != nil {
		input.TitleAuto = *titleAuto
	}
	if input.AccessMode != nil && *input.AccessMode != "approval-required" {
		return installedThreadCreateInput{}, core.Error{Kind: core.Conflict, Detail: "installed Thread creation supports approval-required access"}
	}
	if input.CWD != nil && strings.ContainsRune(*input.CWD, 0) {
		return installedThreadCreateInput{}, core.Error{Kind: core.Invalid, Detail: "cwd contains a NUL character"}
	}
	if input.Model != nil && (len(*input.Model) > 256 || strings.HasPrefix(*input.Model, "-") || strings.ContainsRune(*input.Model, 0)) {
		return installedThreadCreateInput{}, core.Error{Kind: core.Invalid, Detail: "Invalid model selection."}
	}
	if input.Effort != nil {
		caps, _ := savedCapabilitiesFor(input.Provider)
		if !slices.ContainsFunc(caps.Efforts, func(level string) bool { return strings.EqualFold(level, *input.Effort) }) {
			return installedThreadCreateInput{}, core.Error{Kind: core.Conflict, Detail: "this reasoning effort is unavailable for installed Codex creation"}
		}
	}
	return input, nil
}

func installedThreadCreateText(fields map[string]json.RawMessage, key string) *string {
	raw := httpjson.StringField(fields, key)
	if raw == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
