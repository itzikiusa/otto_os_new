package sessionshttp

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
)

func nativeQuestionInvalid(detail string) error {
	return core.Error{Kind: core.Invalid, Detail: detail}
}
func nativeQuestionHandle(value string) bool {
	if len(value) != 67 || !strings.HasPrefix(value, "nr_") {
		return false
	}
	for _, r := range value[3:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// Strict response envelope. Duplicate question keys cannot be silently replaced
// by encoding/json's map decoder. Answers remain request-local ephemeral data.
func nativeQuestionBody(r *http.Request) (uint64, map[string][]string, error) {
	media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || !(media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		return 0, nil, core.Error{Kind: core.UnsupportedMedia, Detail: "native decisions require application/json"}
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024+1))
	if e != nil {
		return 0, nil, nativeQuestionInvalid("could not read native decision body")
	}
	if len(raw) > 2*1024*1024 {
		return 0, nil, core.Error{Kind: core.PayloadTooLarge, Detail: "native decision body exceeds limit"}
	}
	if !utf8.Valid(raw) {
		return 0, nil, nativeQuestionInvalid("native decision body must be UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	token, e := d.Token()
	if e != nil || token != json.Delim('{') {
		return 0, nil, nativeQuestionInvalid("native decision body must be an object")
	}
	seen := map[string]bool{}
	var epoch string
	var answers map[string][]string
	total := 0
	for d.More() {
		key, e := d.Token()
		name, ok := key.(string)
		if e != nil || !ok || seen[name] || (name != "epoch" && name != "answers") {
			return 0, nil, nativeQuestionInvalid("unknown or duplicate native decision field")
		}
		seen[name] = true
		if name == "epoch" {
			if d.Decode(&epoch) != nil {
				return 0, nil, nativeQuestionInvalid("native epoch must be a decimal string")
			}
			continue
		}
		token, e = d.Token()
		if e != nil || token != json.Delim('{') {
			return 0, nil, nativeQuestionInvalid("native answers must be a question object")
		}
		answers = map[string][]string{}
		for d.More() {
			key, e = d.Token()
			id, ok := key.(string)
			if e != nil || !ok || id == "" || len(id) > 256 || len(answers) >= 16 {
				return 0, nil, nativeQuestionInvalid("invalid native question identity or count")
			}
			if _, duplicate := answers[id]; duplicate {
				return 0, nil, nativeQuestionInvalid("duplicate native question answer")
			}
			var values []string
			if d.Decode(&values) != nil || len(values) == 0 || len(values) > 16 {
				return 0, nil, nativeQuestionInvalid("native answers must be nonempty string arrays")
			}
			for _, value := range values {
				if value == "" || len(value) > 8192 {
					return 0, nil, nativeQuestionInvalid("native answer text exceeds limit")
				}
				total += len(value)
				if total > 64*1024 {
					return 0, nil, nativeQuestionInvalid("native answer aggregate exceeds limit")
				}
			}
			answers[id] = values
		}
		if _, e = d.Token(); e != nil {
			return 0, nil, nativeQuestionInvalid("invalid native answers JSON")
		}
	}
	if _, e = d.Token(); e != nil {
		return 0, nil, nativeQuestionInvalid("invalid native decision JSON")
	}
	var trailing any
	if e = d.Decode(&trailing); e != io.EOF {
		return 0, nil, nativeQuestionInvalid("native decision has trailing JSON")
	}
	if !seen["epoch"] || !seen["answers"] {
		return 0, nil, nativeQuestionInvalid("native decision requires epoch and answers")
	}
	value, e := parseNativeEpoch(epoch)
	if e != nil {
		return 0, nil, e
	}
	return value, answers, nil
}

func (h *handler) nativeQuestions(w http.ResponseWriter, r *http.Request, a auth.Context, rt route) {
	// Decisions and their display content are human-only. Ordinary native text
	// Send/Stop keep their existing agent/share rights in nativeControl unchanged.
	if !human(a) {
		problem(w, r, forbidden("native request content and decisions require a human credential"))
		return
	}
	if rt.action == "native-requests" {
		row, e := h.o.Manager.Get(r.Context(), rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Policy.Workspace(r.Context(), a, row.WorkspaceID, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Policy.Session(r.Context(), a, row); e != nil {
			problem(w, r, e)
			return
		}
		value, e := h.o.Manager.NativeRequests(r.Context(), rt.id)
		respond(w, r, value, e)
		return
	}
	handle, ok := pathID(w, rt.request)
	if !ok {
		return
	}
	if !nativeQuestionHandle(handle) {
		problem(w, r, nativeQuestionInvalid("native request handle must be nr_ followed by 64 lowercase hexadecimal characters"))
		return
	}
	// This closure resolves the same current credential and editor/input/resource
	// policy again on the existing sole response writer; it cannot change actor.
	check := h.nativeReauthorize(r, a, rt)
	if e := check(r.Context()); e != nil {
		problem(w, r, e)
		return
	}
	epoch, answers, e := nativeQuestionBody(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	e = h.o.Manager.HumanAnswerNativeQuestionsChecked(r.Context(), rt.id, a.EffectiveUser.ID, false, epoch, handle, answers, check)
	if e != nil {
		problem(w, r, e)
		return
	}
	// Physical response acceptance is not provider resolution. Preserve actual
	// pending/submitted state until the real typed resolution/retirement occurs.
	value, e := h.o.Manager.NativeRequests(r.Context(), rt.id)
	respond(w, r, value, e)
}
