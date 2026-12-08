package sqlast

import (
	"bytes"
	"context"
	"encoding/json"
)

type Parser interface {
	Parse(context.Context, Dialect, string) (*Document, error)
	Tokenize(context.Context, TokenizeRequest) (*Tokens, error)
	Format(context.Context, FormatRequest) (string, error)
}
type TokenizeRequest struct {
	Dialect       Dialect
	SQL           string
	Unescape      bool
	RetainPartial bool
}
type FormatRequest struct {
	Category string
	Style    string
	Node     json.RawMessage
}

// Statement preserves the complete upstream serde AST, including fields a
// particular policy/translation consumer does not inspect.
type Statement struct {
	Kind string
	Node json.RawMessage
	Raw  json.RawMessage
}

func (s *Statement) UnmarshalJSON(raw []byte) error {
	kind, node, err := variant(raw)
	if err != nil {
		return err
	}
	s.Kind = kind
	s.Node = append(json.RawMessage(nil), node...)
	s.Raw = append(json.RawMessage(nil), raw...)
	return nil
}
func variant(raw []byte) (string, json.RawMessage, error) {
	var unit string
	if json.Unmarshal(raw, &unit) == nil && unit != "" {
		return unit, nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 1 {
		return "", nil, ErrProtocol
	}
	for name, payload := range fields {
		if name == "" || bytes.Equal(payload, []byte("null")) {
			return "", nil, ErrProtocol
		}
		return name, payload, nil
	}
	return "", nil, ErrProtocol
}

type Value struct {
	Kind string
	Node json.RawMessage
	Raw  json.RawMessage
}

func (v *Value) UnmarshalJSON(raw []byte) error {
	kind, node, err := variant(raw)
	if err != nil {
		return err
	}
	v.Kind = kind
	v.Node = append(json.RawMessage(nil), node...)
	v.Raw = append(json.RawMessage(nil), raw...)
	return nil
}

// StringLiteral reports exactly the source SqlTextLiteral visitor's variants.
func (v Value) StringLiteral() (string, bool) {
	switch v.Kind {
	case "SingleQuotedString", "DoubleQuotedString", "EscapedStringLiteral", "NationalStringLiteral", "TripleSingleQuotedString", "TripleDoubleQuotedString":
		var text string
		if json.Unmarshal(v.Node, &text) == nil {
			return text, true
		}
	case "DollarQuotedString":
		var dollar struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(v.Node, &dollar) == nil {
			return dollar.Value, true
		}
	}
	return "", false
}

type ValueWithSpan struct {
	Value Value `json:"value"`
	Span  Span  `json:"span"`
}
type BodyShape struct {
	fields map[string]bool
	Kind   string      `json:"kind"`
	Into   bool        `json:"into"`
	Query  *QueryShape `json:"query"`
	Left   *BodyShape  `json:"left"`
	Right  *BodyShape  `json:"right"`
}
type QueryShape struct {
	fields map[string]bool
	Body   *BodyShape    `json:"body"`
	With   []*QueryShape `json:"with"`
}

// SyntaxNode records source syntax, never a read/allowed/operation result.
// Query-hook Payload uses Body/With directly. Statement Query uses Query.
type SyntaxNode struct {
	fields         map[string]bool
	Kind           string          `json:"kind"`
	Name           string          `json:"name"`
	DataType       string          `json:"data_type"`
	HasArgs        bool            `json:"has_args"`
	ArgumentValues []ValueWithSpan `json:"argument_values"`
	Query          *QueryShape     `json:"query"`
	Body           *BodyShape      `json:"body"`
	With           []*QueryShape   `json:"with"`
	Analyze        bool            `json:"analyze"`
	Options        json.RawMessage `json:"options"`
	StatementKind  string          `json:"statement_kind"`
}
type VisitEvent struct {
	Phase   string      `json:"phase"`
	Hook    string      `json:"hook"`
	ID      uint64      `json:"id"`
	Parent  *uint64     `json:"parent"`
	Display string      `json:"display"`
	Payload *SyntaxNode `json:"payload"`
}
type Document struct {
	ParserVersion string       `json:"parser_version"`
	Statements    []Statement  `json:"statements"`
	Visit         []VisitEvent `json:"visit"`
}

func DecodeDocument(raw []byte) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil || doc.ParserVersion != ParserVersion || doc.Statements == nil || doc.Visit == nil {
		return nil, ErrProtocol
	}
	roots := 0
	stack := []VisitEvent{}
	seen := map[uint64]bool{}
	for _, e := range doc.Visit {
		if !validHook(e.Hook) {
			return nil, ErrProtocol
		}
		if e.ID == 0 {
			return nil, ErrProtocol
		}
		switch e.Phase {
		case "pre":
			if seen[e.ID] {
				return nil, ErrProtocol
			}
			seen[e.ID] = true
			if len(stack) == 0 {
				if e.Hook != "statement" {
					return nil, ErrProtocol
				}
				roots++
				if e.Parent != nil {
					return nil, ErrProtocol
				}
			} else if e.Parent == nil || *e.Parent != stack[len(stack)-1].ID {
				return nil, ErrProtocol
			}
			if !validPayload(e) {
				return nil, ErrProtocol
			}
			stack = append(stack, e)
		case "post":
			if len(stack) == 0 || stack[len(stack)-1].ID != e.ID || stack[len(stack)-1].Hook != e.Hook {
				return nil, ErrProtocol
			}
			stack = stack[:len(stack)-1]
		default:
			return nil, ErrProtocol
		}
	}
	if len(stack) != 0 || roots != len(doc.Statements) {
		return nil, ErrProtocol
	}
	return &doc, nil
}

func validHook(hook string) bool {
	switch hook {
	case "statement", "query", "select", "table_factor", "expr", "relation", "value", "ident", "order_by", "order_by_expr", "group_by":
		return true
	}
	return false
}
func validQuery(q *QueryShape) bool {
	if q == nil || !hasFields(q.fields, "body", "with") || !validBody(q.Body) {
		return false
	}
	for _, cte := range q.With {
		if !validQuery(cte) {
			return false
		}
	}
	return true
}
func validBody(body *BodyShape) bool {
	if body == nil {
		return false
	}
	switch body.Kind {
	case "Select":
		return hasFields(body.fields, "kind", "into")
	case "Values", "Insert", "Update", "Delete", "Merge", "Table":
		return hasFields(body.fields, "kind")
	case "Query":
		return hasFields(body.fields, "kind", "query") && validQuery(body.Query)
	case "SetOperation":
		return hasFields(body.fields, "kind", "left", "right") && validBody(body.Left) && validBody(body.Right)
	}
	return false
}
func validPayload(e VisitEvent) bool {
	p := e.Payload
	switch e.Hook {
	case "query":
		return p != nil && hasFields(p.fields, "body", "with") && validQuery(&QueryShape{Body: p.Body, With: p.With, fields: p.fields})
	case "statement":
		if p == nil {
			return false
		}
		switch p.Kind {
		case "Query":
			return hasFields(p.fields, "kind", "query") && validQuery(p.Query)
		case "Explain":
			return hasFields(p.fields, "kind", "analyze", "options", "statement_kind", "query") && (p.StatementKind == "Query" && validQuery(p.Query) || p.StatementKind == "Other" && p.Query == nil)
		case "ExplainTable", "Insert", "Update", "Delete", "Truncate", "CreateTable", "AlterTable", "CreateIndex", "Drop", "Other":
			return hasFields(p.fields, "kind")
		}
		return false
	case "expr":
		if p == nil {
			return false
		}
		switch p.Kind {
		case "Function":
			return hasFields(p.fields, "kind", "name", "argument_values") && p.ArgumentValues != nil
		case "Cast", "TypedString":
			return hasFields(p.fields, "kind", "data_type")
		case "Other":
			return hasFields(p.fields, "kind")
		}
		return false
	case "table_factor":
		if p == nil {
			return false
		}
		switch p.Kind {
		case "Table":
			return hasFields(p.fields, "kind", "name", "has_args", "argument_values") && p.ArgumentValues != nil
		case "Function":
			return hasFields(p.fields, "kind", "name", "argument_values") && p.ArgumentValues != nil
		case "Derived", "NestedJoin", "Other":
			return hasFields(p.fields, "kind")
		}
		return false
	case "relation":
		return e.Display != "" && p == nil
	}
	return p == nil
}

// These are private syntax DTOs, not serde ASTs. Exact emitted fields are
// required so omitted data cannot become a zero-valued read-proof condition.
func hasFields(fields map[string]bool, names ...string) bool {
	if len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		if !fields[name] {
			return false
		}
	}
	return true
}
func syntaxFields(raw []byte, names ...string) (map[string]bool, error) {
	fields, err := object(raw, names...)
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for key, value := range fields {
		present[key] = true
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) && key != "with" && key != "options" && key != "query" {
			return nil, ErrProtocol
		}
	}
	return present, nil
}
func (body *BodyShape) UnmarshalJSON(raw []byte) error {
	type alias BodyShape
	fields, err := syntaxFields(raw, "kind", "into", "query", "left", "right")
	if err != nil {
		return err
	}
	var value alias
	if json.Unmarshal(raw, &value) != nil {
		return ErrProtocol
	}
	*body = BodyShape(value)
	body.fields = fields
	return nil
}
func (query *QueryShape) UnmarshalJSON(raw []byte) error {
	type alias QueryShape
	fields, err := syntaxFields(raw, "body", "with")
	if err != nil {
		return err
	}
	var value alias
	if json.Unmarshal(raw, &value) != nil {
		return ErrProtocol
	}
	*query = QueryShape(value)
	query.fields = fields
	return nil
}
func (node *SyntaxNode) UnmarshalJSON(raw []byte) error {
	type alias SyntaxNode
	fields, err := syntaxFields(raw, "kind", "name", "data_type", "has_args", "argument_values", "query", "body", "with", "analyze", "options", "statement_kind")
	if err != nil {
		return err
	}
	var value alias
	if json.Unmarshal(raw, &value) != nil {
		return ErrProtocol
	}
	*node = SyntaxNode(value)
	node.fields = fields
	return nil
}

func (value *ValueWithSpan) UnmarshalJSON(raw []byte) error {
	type alias ValueWithSpan
	fields, err := object(raw, "value", "span")
	if err != nil || len(fields) != 2 || bytes.Equal(fields["value"], []byte("null")) || bytes.Equal(fields["span"], []byte("null")) {
		return ErrProtocol
	}
	var decoded alias
	if json.Unmarshal(raw, &decoded) != nil {
		return ErrProtocol
	}
	*value = ValueWithSpan(decoded)
	return nil
}
