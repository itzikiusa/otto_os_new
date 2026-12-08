// Package designassist owns Design Hall's agent-assisted draft lifecycle.
// The artifact store and actual agent runner retain their existing authority.
package designassist

import (
	"encoding/json"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxFindings = 20
const MaxSelectionBytes = 4096
const MaxBriefBytes = 16 * 1024
const MaxReferences = 8

type Mode string

const (
	Generate Mode = "generate"
	Refine   Mode = "refine"
	Critique Mode = "critique"
	A11y     Mode = "a11y"
	Variant  Mode = "variant"
)

func ParseMode(s *string) (Mode, error) {
	v := "refine"
	if s != nil && strings.TrimSpace(*s) != "" {
		v = strings.TrimSpace(*s)
	}
	switch Mode(v) {
	case Generate, Refine, Critique, A11y:
		return Mode(v), nil
	}
	return "", invalid("mode must be generate | refine | critique | a11y, not " + rustdebug.Quote(v))
}
func (m Mode) Edits() bool   { return m != Critique }
func invalid(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }

type Adapter struct {
	Format, AgentFile, Fence, Kind string
	CanvasInner                    *string
}

func AdapterFor(format string, doc []byte) (Adapter, error) {
	spec := designhall.Spec(format)
	if spec == nil {
		return Adapter{}, invalid("unknown design format " + rustdebug.Quote(format))
	}
	if spec.Encoding == designhall.EncodingBinary {
		return Adapter{}, invalid(format + " artifacts are binary and not agent-editable — upload a new version instead")
	}
	a := Adapter{Format: format, AgentFile: spec.FileName, Fence: "json", Kind: "ONE complete, valid JSON document of this format (keep its `type` and `version`)"}
	switch format {
	case "html":
		a.Fence = "html"
		a.Kind = "ONE complete, self-contained HTML document"
	case "svg":
		a.Fence = "svg"
		a.Kind = "ONE complete SVG document"
	case "mermaid":
		a.Fence = "mermaid"
		a.Kind = "ONE complete, valid Mermaid diagram"
	case "d2":
		a.Fence = "d2"
		a.Kind = "ONE complete, valid D2 diagram"
	case "excalidraw":
		a.Kind = "ONE complete, valid Excalidraw JSON document"
	case "scene3d":
		a.Kind = "ONE complete, valid `otto-scene3d` JSON document"
	case "otto-canvas":
		v, _ := orderedjson.Decode(doc)
		inner, _ := field(v, "format").(string)
		switch inner {
		case "excalidraw":
			a.AgentFile = "source.excalidraw.json"
			a.Kind = "ONE complete, valid Excalidraw JSON document (a whiteboard's source)"
		case "d2":
			a.AgentFile = "source.d2"
			a.Fence = "d2"
			a.Kind = "ONE complete, valid D2 diagram (a whiteboard's source)"
		default:
			inner = "mermaid"
			a.AgentFile = "source.mmd"
			a.Fence = "mermaid"
			a.Kind = "ONE complete, valid Mermaid diagram (a whiteboard's source)"
		}
		a.CanvasInner = &inner
	}
	return a, nil
}
func (a Adapter) Source(doc []byte) string {
	if a.CanvasInner == nil {
		return rustutf8.Lossy(doc)
	}
	v, _ := orderedjson.Decode(doc)
	if s, ok := field(v, "source").(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return canvasBase(*a.CanvasInner)
}
func (a Adapter) Wrap(base []byte, src string) ([]byte, error) {
	if a.CanvasInner == nil {
		return []byte(src), nil
	}
	inner := *a.CanvasInner
	if inner == "excalidraw" {
		v, e := orderedjson.Decode([]byte(src))
		if e != nil || object(v) == nil {
			return nil, invalid("the whiteboard's Excalidraw source is not a JSON object")
		}
	}
	v, _ := orderedjson.Decode(base)
	o := object(v)
	if o == nil {
		o = orderedjson.New()
		o.Set("type", "otto-canvas")
		o.Set("version", uint64(1))
	}
	o.Set("format", inner)
	o.Set("source", src)
	return orderedjson.Marshal(o)
}
func canvasBase(inner string) string {
	switch inner {
	case "excalidraw":
		return "{\n  \"type\": \"excalidraw\",\n  \"version\": 2,\n  \"source\": \"otto\",\n  \"elements\": []\n}\n"
	case "d2":
		return "direction: right\n"
	default:
		return "flowchart TD\n"
	}
}
func object(v any) *orderedjson.Object { o, _ := v.(*orderedjson.Object); return o }
func field(v any, k string) any {
	o := object(v)
	if o == nil {
		return nil
	}
	x, _ := o.Get(k)
	return x
}
func SummaryLine(reply string) *string {
	for _, l := range strings.Split(reply, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "```") {
			s := takeChars(l, 300)
			return &s
		}
	}
	return nil
}
func takeChars(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	end := max(n-64, 0)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n\n… (context truncated at the size cap)\n"
}

var stopwords = strings.Fields("about also could from have into just like make more need please should some than that their them then they this those very want what when where which while with would your")

func PromptTerms(prompt string, n int) []string {
	words := strings.FieldsFunc(prompt, func(c rune) bool {
		return !(unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.Is(unicode.Other_Alphabetic, c))
	})
	lower := cases.Lower(language.Und)
	out := []string{}
	for _, w := range words {
		w = lower.String(w)
		digits := true
		for _, c := range w {
			if c < '0' || c > '9' {
				digits = false
				break
			}
		}
		if utf8.RuneCountInString(w) < 4 || digits {
			continue
		}
		stop := false
		for _, s := range stopwords {
			if s == w {
				stop = true
				break
			}
		}
		if !stop {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := utf8.RuneCountInString(out[i]), utf8.RuneCountInString(out[j])
		if a != b {
			return a > b
		}
		return out[i] < out[j]
	})
	dedup := out[:0]
	for _, w := range out {
		if len(dedup) == 0 || dedup[len(dedup)-1] != w {
			dedup = append(dedup, w)
		}
	}
	if len(dedup) > max(n, 0) {
		dedup = dedup[:max(n, 0)]
	}
	return dedup
}
func ParseRefSpec(ref string) (string, *int64, bool) {
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "otto://") {
		ref = designhall.DesignURIPrefix + ref
	}
	u := designhall.ParseDesignURI(ref)
	if u == nil {
		return "", nil, false
	}
	var seq *int64
	if u.Version.Kind == designhall.VersionSeq {
		n := u.Version.Seq
		seq = &n
	}
	return u.ArtifactID, seq, true
}
func ParseFindings(raw []byte) []json.RawMessage {
	out := []json.RawMessage{}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return out
	}
	arr, ok := v.([]any)
	if !ok {
		arr, _ = field(v, "findings").([]any)
	}
	for _, x := range arr {
		if object(x) == nil {
			continue
		}
		b, e := orderedjson.Marshal(x)
		if e == nil && len(b) <= 2048 {
			out = append(out, b)
			if len(out) == MaxFindings {
				break
			}
		}
	}
	return out
}
func LearningMode(settings []byte) string {
	v, _ := orderedjson.Decode(settings)
	if field(v, "design_learning") == "off" {
		return "off"
	}
	return "suggest"
}
func StoredSession(meta []byte, provider string) *string {
	v, _ := orderedjson.Decode(meta)
	a := field(v, "assist")
	sid, _ := field(a, "session_id").(string)
	p, _ := field(a, "provider").(string)
	if sid != "" && (p == "" || p == provider) {
		return &sid
	}
	return nil
}
func ValidateDocument(format string, b []byte) error {
	return validateDocumentWithDeep(format, b, designhall.ValidateHostContent)
}

func validateDocumentWithDeep(format string, b []byte, deep func(string, []byte) error) error {
	spec := designhall.Spec(format)
	if spec == nil {
		return invalid(fmt.Sprintf("unknown design format %s", rustdebug.Quote(format)))
	}
	if e := designhall.ValidateContent(*spec, b); e != nil {
		return e
	}
	return deep(format, b)
}

func (m Mode) Instructions() string {
	switch m {
	case Generate:
		return "MODE: generate — create a fresh design for the request. You may replace the current content entirely; keep the document valid."
	case Refine:
		return "MODE: refine — make the requested change to the current design and keep everything else intact."
	case Critique:
		return "MODE: critique — do NOT modify the design file. Review it for hierarchy, rhythm, contrast, copy clarity, brand adherence and the team rules. Write your findings to `findings.json` as a JSON array (≤ 20) of {\"severity\":\"high|medium|low\",\"rule\":\"…\",\"message\":\"…\",\"node_id\":\"…\",\"fix\":\"…\"}."
	case A11y:
		return "MODE: a11y — fix accessibility problems IN PLACE: text contrast ≥ 4.5:1 (3:1 for large text), alt text on images, tap targets ≥ 44 px at mobile width, a logical heading order, visible focus and reduced-motion defaults. Also list what you fixed in `findings.json` as a JSON array of {\"rule\":\"…\",\"message\":\"…\",\"node_id\":\"…\",\"fixed\":true}."
	case Variant:
		return "MODE: variant — draw ONE distinct direction for the request (see DIRECTION below); other agents draw the other directions in parallel."
	}
	return ""
}
