// Package agentrefs resolves source friendly references only among rows exposed
// by the caller's actual list endpoints. This pure layer grants no authority.
package agentrefs

import (
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type Scope uint8

const (
	Workspace Scope = iota
	Library
	Global
)

type Kind struct {
	Key, Noun       string
	Scope           Scope
	List, Rows, Row string
	Names, Keep     []string
	ListTool        string
	SoleDefault     bool
}

func cloneKind(k Kind) Kind {
	k.Names = append([]string(nil), k.Names...)
	if k.Keep != nil {
		k.Keep = append([]string{}, k.Keep...)
	}
	return k
}
func Kinds() []Kind {
	out := make([]Kind, len(sourceKinds))
	for i, k := range sourceKinds {
		out[i] = cloneKind(k)
	}
	return out
}
func KindOf(key string) (Kind, bool) {
	for _, k := range sourceKinds {
		if k.Key == key {
			return cloneKind(k), true
		}
	}
	return Kind{}, false
}

type Listing struct{ ID, Name string }
type Candidate struct {
	ID                         string
	WorkspaceID, WorkspaceName *string
	Label                      string
	Row                        any
}

func field(value any, key string) any {
	if object, ok := value.(*orderedjson.Object); ok {
		v, _ := object.Get(key)
		return v
	}
	object, _ := value.(map[string]any)
	return object[key]
}
func stringField(value any, key string) string { text, _ := field(value, key).(string); return text }
func ptr(s string) *string                     { return &s }
func idOf(row any) (string, bool) {
	value := field(row, "id")
	if text, ok := value.(string); ok {
		return text, text != ""
	}
	switch value.(type) {
	case json.Number, int, int64, uint64, float64:
		raw, err := orderedjson.Marshal(value)
		return string(raw), err == nil
	}
	return "", false
}
func RowsOf(kind Kind, value any) []any {
	if kind.Rows != "" {
		value = field(value, kind.Rows)
	}
	items, _ := value.([]any)
	out := make([]any, 0, len(items))
	for _, item := range items {
		if kind.Row != "" {
			if nested := field(item, kind.Row); nested != nil {
				item = nested
			} else if object, ok := item.(*orderedjson.Object); ok {
				if nested, present := object.Get(kind.Row); present {
					item = nested
				}
			} else if object, ok := item.(map[string]any); ok {
				if nested, present := object[kind.Row]; present {
					item = nested
				}
			}
		}
		out = append(out, orderedjson.Clone(item))
	}
	return out
}
func CandidatesFrom(kind Kind, value any, listing *Listing) []Candidate {
	out := []Candidate{}
	for _, row := range RowsOf(kind, value) {
		id, ok := idOf(row)
		if !ok {
			continue
		}
		label := ""
		for _, name := range kind.Names {
			if text := stringField(row, name); text != "" {
				label = text
				break
			}
		}
		candidate := Candidate{ID: id, Label: label, Row: row}
		if kind.Scope == Workspace && listing != nil {
			own := stringField(row, "workspace_id")
			if own != "" && own != listing.ID {
				candidate.WorkspaceID = ptr(own)
			} else {
				candidate.WorkspaceID = ptr(listing.ID)
				candidate.WorkspaceName = ptr(listing.Name)
			}
		} else if kind.Key == "workspace" {
			candidate.WorkspaceID = ptr(id)
			candidate.WorkspaceName = ptr(label)
		}
		out = append(out, candidate)
	}
	return out
}
func (c Candidate) JSON(kind Kind, current *string) any {
	value := orderedjson.Clone(c.Row)
	if kind.Keep != nil {
		if _, ok := value.(*orderedjson.Object); ok {
			out := orderedjson.New()
			for _, key := range kind.Keep {
				if item, present := value.(*orderedjson.Object).Get(key); present {
					out.Set(key, item)
				}
			}
			value = out
		} else if object, ok := value.(map[string]any); ok {
			out := orderedjson.New()
			for _, key := range kind.Keep {
				if item, present := object[key]; present {
					out.Set(key, item)
				}
			}
			value = out
		}
	}
	if kind.Scope == Workspace {
		if object, ok := value.(*orderedjson.Object); ok {
			object.Set("workspace_id", optionString(c.WorkspaceID))
			object.Set("workspace_name", optionString(c.WorkspaceName))
			object.Set("current", current != nil && c.WorkspaceID != nil && *current == *c.WorkspaceID)
		} else if object, ok := value.(map[string]any); ok {
			object["workspace_id"] = optionString(c.WorkspaceID)
			object["workspace_name"] = optionString(c.WorkspaceName)
			object["current"] = current != nil && c.WorkspaceID != nil && *current == *c.WorkspaceID
		}
	}
	return value
}
func (c Candidate) describe() string {
	if c.WorkspaceName != nil {
		return c.ID + "  " + c.Label + "  (workspace: " + *c.WorkspaceName + ")"
	}
	return c.ID + "  " + c.Label
}

type MatchKind uint8

const (
	None MatchKind = iota
	One
	Ambiguous
)

type ByKind uint8

const (
	ByID ByKind = iota
	ByField
	BySole
)

type MatchedBy struct {
	Kind  ByKind
	Field int
}

func (by MatchedBy) Describe(kind Kind) string {
	switch by.Kind {
	case ByID:
		return "id"
	case BySole:
		return "only_candidate"
	default:
		if by.Field >= 0 && by.Field < len(kind.Names) {
			return kind.Names[by.Field]
		}
		return "name"
	}
}

type Match struct {
	Kind      MatchKind
	Candidate Candidate
	By        MatchedBy
	Hits      []Candidate
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
func MatchRef(kind Kind, candidates []Candidate, reference string, prefer *string) Match {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return Match{Kind: None}
	}
	for _, candidate := range candidates {
		if candidate.ID == reference {
			return Match{Kind: One, Candidate: candidate, By: MatchedBy{Kind: ByID}}
		}
	}
	for i, key := range kind.Names {
		hits := []Candidate{}
		for _, candidate := range candidates {
			if text, ok := field(candidate.Row, key).(string); ok && asciiEqualFold(strings.TrimSpace(text), reference) {
				hits = append(hits, candidate)
			}
		}
		if len(hits) == 0 {
			continue
		}
		if len(hits) == 1 {
			return Match{Kind: One, Candidate: hits[0], By: MatchedBy{Kind: ByField, Field: i}}
		}
		preferred := []Candidate{}
		if prefer != nil {
			for _, candidate := range hits {
				if candidate.WorkspaceID != nil && *candidate.WorkspaceID == *prefer {
					preferred = append(preferred, candidate)
				}
			}
		}
		if len(preferred) == 1 {
			return Match{Kind: One, Candidate: preferred[0], By: MatchedBy{Kind: ByField, Field: i}}
		}
		return Match{Kind: Ambiguous, Hits: hits}
	}
	return Match{Kind: None}
}

const MaxListed = 25

func AmbiguousError(kind Kind, arg, reference string, hits []Candidate) error {
	lines := []string{}
	for _, candidate := range hits[:min(len(hits), MaxListed)] {
		lines = append(lines, "- "+candidate.describe())
	}
	return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%s reference '%s' matches %d %ss — pass one of these ids as %s:\n%s", kind.Noun, reference, len(hits), kind.Noun, arg, strings.Join(lines, "\n"))}
}
func sourceLower(value string) string { return cases.Lower(language.Und).String(value) }
func NotFoundError(kind Kind, arg, reference string, candidates []Candidate) error {
	if len(candidates) == 0 {
		return core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("no %s matches '%s': you have no %ss in any workspace you can read (call %s to check).", kind.Noun, reference, kind.Noun, kind.ListTool)}
	}
	needle := sourceLower(strings.TrimSpace(reference))
	near := []Candidate{}
	if len(needle) >= 3 {
		for _, candidate := range candidates {
			label := sourceLower(candidate.Label)
			if label != "" && (strings.Contains(label, needle) || strings.Contains(needle, label)) {
				near = append(near, candidate)
			}
		}
	}
	heading, pool := "Available", candidates
	if len(near) > 0 {
		heading, pool = "Closest matches", near
	}
	lines := []string{}
	for _, candidate := range pool[:min(len(pool), MaxListed)] {
		lines = append(lines, "- "+candidate.describe())
	}
	listing := strings.Join(lines, "\n")
	if more := len(pool) - MaxListed; more > 0 {
		listing += fmt.Sprintf("\n… and %d more — call %s for the full list", more, kind.ListTool)
	}
	what := fmt.Sprintf("no %s matches '%s'", kind.Noun, reference)
	if strings.TrimSpace(reference) == "" {
		what = arg + " is required"
	}
	return core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("%s (searched %d %ss across every workspace you can read). %s:\n%s\nPass an id above as %s (a name works too).", what, len(candidates), kind.Noun, heading, listing, arg)}
}
func LooksLikeID(text string) bool {
	text = strings.TrimSpace(text)
	ulid := len(text) == 26
	integer := text != "" && len(text) <= 12
	for _, b := range []byte(text) {
		digit := b >= '0' && b <= '9'
		integer = integer && digit
		upper := b >= 'A' && b <= 'Z' && b != 'I' && b != 'L' && b != 'O' && b != 'U'
		ulid = ulid && (digit || upper)
	}
	return ulid || integer
}
func StatusError(status int, text string) error {
	full := outward.SelfCallError(status, text)
	_, message, ok := strings.Cut(full, ": ")
	if !ok {
		message = full
	}
	kind := core.Upstream
	prefix := ""
	switch status {
	case 400:
		kind, prefix = core.Invalid, "invalid: "
	case 403:
		kind, prefix = core.Forbidden, "forbidden: "
	case 404:
		kind, prefix = core.NotFound, "not found: "
	case 409:
		kind, prefix = core.Conflict, "conflict: "
	}
	if kind == core.Upstream {
		return core.Error{Kind: kind, Detail: full}
	}
	return core.Error{Kind: kind, Detail: strings.TrimPrefix(message, prefix)}
}

func optionString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
