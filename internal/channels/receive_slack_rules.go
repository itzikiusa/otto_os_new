package channels

import (
	"math"
	"strings"
	"sync"

	"otto/internal/orderedjson"
	"otto/internal/rustfloat"
)

const slackDedupCap = 2000

type slackDedupWindow struct {
	mu    sync.Mutex
	set   map[string]struct{}
	order []string
}

func newSlackDedupWindow() *slackDedupWindow {
	return &slackDedupWindow{set: make(map[string]struct{})}
}
func (w *slackDedupWindow) insert(key string, capacity int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.set[key]; ok {
		return false
	}
	for len(w.order) >= max(capacity, 1) {
		delete(w.set, w.order[0])
		w.order = w.order[1:]
	}
	w.set[key] = struct{}{}
	w.order = append(w.order, key)
	return true
}
func (w *slackDedupWindow) contains(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.set[key]
	return ok
}

var slackSeenRegistry = struct {
	sync.Mutex
	windows map[string]*slackDedupWindow
}{windows: map[string]*slackDedupWindow{}}

func sharedSlackSeen(token string) *slackDedupWindow {
	slackSeenRegistry.Lock()
	defer slackSeenRegistry.Unlock()
	w := slackSeenRegistry.windows[token]
	if w == nil {
		w = newSlackDedupWindow()
		slackSeenRegistry.windows[token] = w
	}
	return w
}
func stripSlackMention(text string) string {
	t := strings.TrimLeftFunc(text, isReceiveWhitespace)
	if strings.HasPrefix(t, "<@") {
		if end := strings.IndexByte(t[2:], '>'); end >= 0 {
			return strings.TrimLeftFunc(t[end+3:], isReceiveWhitespace)
		}
	}
	return t
}
func isReceiveWhitespace(r rune) bool { return strings.TrimSpace(string(r)) == "" }
func decodeSlackText(text string) string {
	control := func(inner string) string {
		target, label, has := strings.Cut(inner, "|")
		for _, prefix := range []string{"@", "#"} {
			if strings.HasPrefix(target, prefix) {
				if has {
					return prefix + label
				}
				return target
			}
		}
		if strings.HasPrefix(target, "!") {
			if has {
				return label
			}
			return "@" + target[1:]
		}
		bare := strings.TrimPrefix(target, "mailto:")
		if has && label != "" && label != bare && !strings.HasSuffix(target, "//"+label) {
			return label + " (" + bare + ")"
		}
		return bare
	}
	var out strings.Builder
	rest := text
	for {
		open := strings.IndexByte(rest, '<')
		if open < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:open])
		after := rest[open+1:]
		close := strings.IndexByte(after, '>')
		if close < 0 {
			out.WriteString(rest[open:])
			break
		}
		out.WriteString(control(after[:close]))
		rest = after[close+1:]
	}
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(out.String(), "&lt;", "<"), "&gt;", ">"), "&amp;", "&")
}
func slackAtValue(v any, path ...string) any {
	for _, key := range path {
		object, ok := v.(*orderedjson.Object)
		if !ok {
			return nil
		}
		v, _ = object.Get(key)
	}
	return v
}
func slackAtString(v any, path ...string) (string, bool) {
	text, ok := slackAtValue(v, path...).(string)
	return text, ok
}
func slackText(v any, path ...string) string { text, _ := slackAtString(v, path...); return text }
func slackFirstString(paths ...any) *string {
	for _, v := range paths {
		if s, ok := v.(string); ok {
			return &s
		}
	}
	return nil
}
func isSlackMembership(subtype string) bool {
	switch subtype {
	case "channel_join", "channel_leave", "group_join", "group_leave":
		return true
	}
	return false
}
func isSlackHumanEdit(event any) bool {
	if slackAtValue(event, "message", "hidden") == true {
		return false
	}
	editedText, ok := slackAtString(event, "message", "edited", "ts")
	if !ok {
		return false
	}
	edited, ok := rustfloat.Parse(editedText)
	if !ok {
		return false
	}
	var at float64
	known := false
	for _, key := range []string{"event_ts", "ts"} {
		if text, ok := slackAtString(event, key); ok {
			if value, ok := rustfloat.Parse(text); ok {
				at = value
				known = true
				break
			}
		}
	}
	if !known {
		return true
	}
	return math.Abs(at-edited) <= 60
}
func slackDedupTimestamp(event any) string {
	original := slackFirstString(slackAtValue(event, "message", "ts"), slackAtValue(event, "ts"))
	value := ""
	if original != nil {
		value = *original
	}
	if edit, ok := slackAtString(event, "message", "edited", "ts"); ok && isSlackHumanEdit(event) {
		return value + "#edit:" + edit
	}
	return value
}
func slackDropReason(event any) string {
	typ := slackText(event, "type")
	if typ != "message" && typ != "app_mention" {
		return "non-message event"
	}
	if _, ok := slackAtString(event, "bot_id"); ok {
		return "bot message (loop prevention)"
	}
	if _, ok := slackAtString(event, "message", "bot_id"); ok {
		return "bot message (loop prevention)"
	}
	subtype := slackText(event, "subtype")
	if subtype == "message_deleted" {
		return "deletion (nothing to forward)"
	}
	if isSlackMembership(subtype) {
		return "membership notice (no user content)"
	}
	if subtype == "message_changed" && !isSlackHumanEdit(event) {
		return "message rewrite (unfurl/attachment, no user edit)"
	}
	return ""
}
func permanentSlackOpenError(code string) bool {
	switch code {
	case "invalid_auth", "not_authed", "account_inactive", "token_revoked", "token_expired", "not_allowed_token_type", "missing_scope", "no_permission", "app_missing_action_url", "two_factor_setup_required":
		return true
	}
	return false
}
func slackOpenErrorDetail(code string) string {
	switch code {
	case "not_allowed_token_type":
		return "Slack rejected the app token: it isn't an app-level token. Paste the xapp-… token (Basic Information → App-Level Tokens), not the xoxb- bot token."
	case "missing_scope", "no_permission":
		return "Slack rejected the app token: it lacks the connections:write scope. Regenerate it with connections:write."
	}
	if permanentSlackOpenError(code) {
		return "Slack rejected the app token (" + code + "). Check that Socket Mode is enabled for the app and paste a current xapp-… token."
	}
	return "Couldn't open a Socket Mode connection (" + code + ")."
}
func redactSlackSocketURL(text, url string) string {
	out := strings.ReplaceAll(text, url, "<redacted-url>")
	if _, query, ok := strings.Cut(url, "?"); ok && query != "" {
		out = strings.ReplaceAll(out, query, "<redacted>")
	}
	return out
}
