package assistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type RouteTarget struct {
	Provider  string  `json:"provider"`
	Model     *string `json:"model"`
	AccountID *string `json:"account_id"`
}
type Targets struct {
	Chat  RouteTarget `json:"chat"`
	Code  RouteTarget `json:"code"`
	Hard  RouteTarget `json:"hard"`
	Voice RouteTarget `json:"voice"`
}
type ExtraKeywords struct {
	Code []string `json:"code"`
	Hard []string `json:"hard"`
}
type RoutingSettings struct {
	Targets        Targets       `json:"targets"`
	ExtraKeywords  ExtraKeywords `json:"extra_keywords"`
	AutoFailover   bool          `json:"auto_failover"`
	MemoryApproval bool          `json:"memory_approval"`
	UpdatedAt      *string       `json:"updated_at"`
}
type RouteDecision struct {
	Provider  string   `json:"provider"`
	Model     *string  `json:"model"`
	AccountID *string  `json:"account_id"`
	Kind      string   `json:"kind"`
	Reason    string   `json:"reason"`
	Matched   []string `json:"matched"`
	Text      string   `json:"text"`
}
type RouteInput struct {
	Text         string
	Voice        bool
	Settings     RoutingSettings
	Pin, Current *RouteTarget
	Limited      []string
	Failover     bool
}

const LongRequestChars = 6000

func stringPointer(v string) *string { return &v }
func cloneString(v *string) *string {
	if v == nil {
		return nil
	}
	return stringPointer(*v)
}
func cloneTarget(t RouteTarget) RouteTarget {
	return RouteTarget{t.Provider, cloneString(t.Model), cloneString(t.AccountID)}
}
func DefaultRoutingSettings() RoutingSettings {
	return RoutingSettings{Targets: Targets{Chat: RouteTarget{Provider: "claude", Model: stringPointer("sonnet")}, Code: RouteTarget{Provider: "codex"}, Hard: RouteTarget{Provider: "claude", Model: stringPointer("opus")}, Voice: RouteTarget{Provider: "claude", Model: stringPointer("haiku")}}, ExtraKeywords: ExtraKeywords{Code: []string{}, Hard: []string{}}}
}
func (t Targets) get(kind string) RouteTarget {
	switch kind {
	case "code":
		return t.Code
	case "hard":
		return t.Hard
	case "voice":
		return t.Voice
	default:
		return t.Chat
	}
}
func (t Targets) all() []RouteTarget { return []RouteTarget{t.Chat, t.Code, t.Hard, t.Voice} }
func lower(s string) string          { return cases.Lower(language.Und).String(s) }
func asciiAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
func hasPhrase(hay, needle string) bool {
	from := 0
	for from <= len(hay) {
		relative := strings.Index(hay[from:], needle)
		if relative < 0 {
			return false
		}
		start := from + relative
		end := start + len(needle)
		if (start == 0 || !asciiAlphanumeric(hay[start-1])) && (end >= len(hay) || !asciiAlphanumeric(hay[end])) {
			return true
		}
		from = start + max(len(needle), 1)
	}
	return false
}
func ParseMention(text string) (*string, string) {
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	rest, ok := strings.CutPrefix(trimmed, "@")
	if !ok {
		return nil, strings.TrimSpace(text)
	}
	for _, provider := range []string{"claude", "codex"} {
		if len(rest) < len(provider) || !strings.EqualFold(rest[:len(provider)], provider) {
			continue
		}
		after := rest[len(provider):]
		r, _ := utf8.DecodeRuneInString(after)
		if after == "" || unicode.IsSpace(r) || r == ':' || r == ',' {
			return stringPointer(provider), strings.TrimSpace(strings.TrimLeft(after, ":,"))
		}
	}
	return nil, strings.TrimSpace(text)
}

var hardPhrases = []string{"think hard", "think harder", "ultrathink", "think deeply", "think carefully", "deep dive", "in depth", "in-depth", "take your time", "multi-hour", "for hours", "thoroughly", "comprehensive plan", "research deeply"}

var codeWords = []string{"code", "script", "bug", "debug", "stack trace", "traceback", "compile", "compiler", "function", "refactor", "regex", "sql", "query", "shell", "bash", "zsh", "terminal", "command line", "cli", "python", "javascript", "typescript", "rust", "golang", "java", "csv", "spreadsheet", "excel", "json", "yaml", "dataframe", "pandas", "git", "commit", "pull request", "unit test", "exception", "segfault", "api endpoint", "dockerfile", "kubernetes"}

var codeExts = []string{".py", ".rs", ".ts", ".tsx", ".js", ".jsx", ".go", ".java", ".sh", ".sql", ".csv", ".xlsx", ".json", ".yaml", ".yml", ".toml", ".rb", ".swift", ".kt", ".c", ".cpp", ".h"}

func fileHint(text string) *string {
	for _, token := range strings.Fields(text) {
		token = strings.Trim(token, "`'\"()[]{},;:!?")
		for _, ext := range codeExts {
			if len(token) > len(ext) && strings.HasSuffix(token, ext) && !strings.HasPrefix(token, "http") {
				return stringPointer(token)
			}
		}
	}
	return nil
}
func Classify(text string, extra ExtraKeywords, voice bool) (string, []string) {
	if voice {
		return "voice", []string{"voice"}
	}
	textLower := lower(text)
	hard := []string{}
	for _, phrase := range append(append([]string{}, hardPhrases...), extra.Hard...) {
		phrase = lower(strings.TrimSpace(phrase))
		if phrase != "" && hasPhrase(textLower, phrase) {
			hard = append(hard, phrase)
		}
	}
	if utf8.RuneCountInString(text) > LongRequestChars {
		hard = append(hard, "long request")
	}
	if len(hard) > 0 {
		return "hard", hard
	}
	code := []string{}
	for _, word := range append(append([]string{}, codeWords...), extra.Code...) {
		word = lower(strings.TrimSpace(word))
		if word != "" && hasPhrase(textLower, word) {
			code = append(code, word)
		}
	}
	if strings.Contains(text, "```") {
		code = append(code, "code block")
	}
	if hint := fileHint(textLower); hint != nil {
		code = append(code, *hint)
	}
	code = slices.Compact(code)
	if len(code) > 0 {
		return "code", code
	}
	return "chat", []string{}
}
func strong(matched []string) bool {
	if len(matched) >= 2 {
		return true
	}
	return slices.ContainsFunc(matched, func(m string) bool { return m == "code block" || m == "long request" || strings.Contains(m, ".") })
}
func build(t RouteTarget, kind, reason string, matched []string, text string) RouteDecision {
	t = cloneTarget(t)
	return RouteDecision{t.Provider, t.Model, t.AccountID, kind, reason, append([]string{}, matched...), text}
}
func Decide(input RouteInput) RouteDecision {
	mention, body := ParseMention(input.Text)
	kind, matched := Classify(body, input.Settings.ExtraKeywords, input.Voice)
	if mention != nil {
		target := input.Settings.Targets.get(kind)
		if target.Provider != *mention {
			target = RouteTarget{Provider: *mention}
			for _, candidate := range input.Settings.Targets.all() {
				if candidate.Provider == *mention {
					target = candidate
					break
				}
			}
		}
		return build(target, kind, "mention", []string{"@" + *mention}, body)
	}
	if input.Pin != nil {
		return build(*input.Pin, kind, "pin", matched, body)
	}
	target := input.Settings.Targets.get(kind)
	reason := "default"
	if len(matched) > 0 {
		reason = "rule"
	}
	if input.Current != nil && input.Current.Provider != target.Provider && !strong(matched) && kind != "voice" {
		target = *input.Current
		reason = "default"
	}
	if input.Failover && slices.Contains(input.Limited, target.Provider) {
		for _, candidate := range input.Settings.Targets.all() {
			if !slices.Contains(input.Limited, candidate.Provider) {
				target = candidate
				reason = "failover"
				break
			}
		}
	}
	return build(target, kind, reason, matched, body)
}
func Alternative(settings RoutingSettings, provider string) *RouteTarget {
	for _, t := range settings.Targets.all() {
		if t.Provider != provider {
			t = cloneTarget(t)
			return &t
		}
	}
	return nil
}
func ValidProvider(provider string) bool {
	if len(provider) == 0 || len(provider) > 40 {
		return false
	}
	for i := range len(provider) {
		if !asciiAlphanumeric(provider[i]) && provider[i] != '-' && provider[i] != '_' {
			return false
		}
	}
	return true
}

var targetSchema = serdejson.Schema{Name: "RouteTarget", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Required: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "account_id", Kind: serdejson.String, Nullable: true, Default: true}}}
var keywordSchema = serdejson.Schema{Name: "ExtraKeywords", Fields: []serdejson.Field{{Name: "code", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "hard", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}}}

func parseTarget(value any) (RouteTarget, error) {
	fields, e := serdejson.ParseContentValue(value, targetSchema)
	if e != nil {
		return RouteTarget{}, e
	}
	var out RouteTarget
	for _, field := range []struct {
		name   string
		target any
	}{{"provider", &out.Provider}, {"model", &out.Model}, {"account_id", &out.AccountID}} {
		if raw, ok := fields[field.name]; ok {
			if e := json.Unmarshal(raw, field.target); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}
func parseKeywords(value any) (ExtraKeywords, error) {
	fields, e := serdejson.ParseContentValue(value, keywordSchema)
	if e != nil {
		return ExtraKeywords{}, e
	}
	out := ExtraKeywords{Code: []string{}, Hard: []string{}}
	for _, field := range []struct {
		name   string
		target any
	}{{"code", &out.Code}, {"hard", &out.Hard}} {
		if raw, ok := fields[field.name]; ok {
			if e := json.Unmarshal(raw, field.target); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}
func MergeSettings(current RoutingSettings, raw json.RawMessage) (RoutingSettings, error) {
	patch, e := orderedjson.Decode(raw)
	if e != nil {
		return RoutingSettings{}, e
	}
	out := current
	out.Targets = Targets{cloneTarget(current.Targets.Chat), cloneTarget(current.Targets.Code), cloneTarget(current.Targets.Hard), cloneTarget(current.Targets.Voice)}
	out.ExtraKeywords = ExtraKeywords{append([]string{}, current.ExtraKeywords.Code...), append([]string{}, current.ExtraKeywords.Hard...)}
	out.UpdatedAt = cloneString(current.UpdatedAt)
	obj, ok := patch.(*orderedjson.Object)
	if !ok {
		return out, nil
	}
	if value, present := obj.Get("targets"); present {
		// Source first inserts every patch Value into serialized Targets, rejecting
		// unknown kinds before it runs the typed Targets visitor. Do not deserialize
		// each patch entry early: that changes the observable failure precedence.
		values := map[string]any{"chat": out.Targets.Chat, "code": out.Targets.Code, "hard": out.Targets.Hard, "voice": out.Targets.Voice}
		if targets, ok := value.(*orderedjson.Object); ok {
			var failure error
			targets.Range(func(kind string, value any) bool {
				if _, known := values[kind]; !known {
					failure = fmt.Errorf("unknown route kind '%s'", kind)
					return false
				}
				values[kind] = value
				return true
			})
			if failure != nil {
				return RoutingSettings{}, failure
			}
		}
		for _, entry := range []struct {
			kind   string
			target *RouteTarget
		}{{"chat", &out.Targets.Chat}, {"code", &out.Targets.Code}, {"hard", &out.Targets.Hard}, {"voice", &out.Targets.Voice}} {
			parsed, e := parseTarget(values[entry.kind])
			if e != nil {
				return RoutingSettings{}, fmt.Errorf("targets: %s", e)
			}
			*entry.target = parsed
		}
		for _, target := range out.Targets.all() {
			if !ValidProvider(target.Provider) {
				return RoutingSettings{}, fmt.Errorf("provider '%s' is not a valid provider name", target.Provider)
			}
		}
	}
	if value, present := obj.Get("extra_keywords"); present {
		keywords, e := parseKeywords(value)
		if e != nil {
			return RoutingSettings{}, fmt.Errorf("extra_keywords: %s", e)
		}
		filter := func(list []string) []string {
			out := []string{}
			for _, word := range list {
				if strings.TrimSpace(word) != "" {
					out = append(out, word)
				}
			}
			return out[:min(len(out), 100)]
		}
		keywords.Code = filter(keywords.Code)
		keywords.Hard = filter(keywords.Hard)
		out.ExtraKeywords = keywords
	}
	if value, present := obj.Get("auto_failover"); present {
		if b, ok := value.(bool); ok {
			out.AutoFailover = b
		}
	}
	if value, present := obj.Get("memory_approval"); present {
		if b, ok := value.(bool); ok {
			out.MemoryApproval = b
		}
	}
	return out, nil
}
