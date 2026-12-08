package mongodb

// This translator ports mongo_sql.rs over the real upstream serde AST. It
// neither tokenizes SQL nor treats a keyword/prefix as proof of read access.
import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"strconv"
	"strings"
)

type sqlTranslator struct {
	ctx    context.Context
	parser sqlast.Parser
	base   map[string]bool
}

func astMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func astList(v any) []any         { a, _ := v.([]any); return a }
func astString(v any) string      { s, _ := v.(string); return s }
func astBool(v any) bool          { b, _ := v.(bool); return b }
func astVariant(v any) (string, any) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	m := astMap(v)
	if len(m) == 1 {
		for k, v := range m {
			return k, v
		}
	}
	return "", nil
}
func object(pairs ...any) jsonObject {
	o := jsonObject{}
	for i := 0; i < len(pairs); i += 2 {
		o.set(pairs[i].(string), pairs[i+1])
	}
	return o
}
func compactSQL(v any) string {
	raw, err := rawJSON(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
func (t sqlTranslator) unsupported(prefix, category string, node any) error {
	raw, err := json.Marshal(node)
	if err != nil {
		return err
	}
	text, err := t.parser.Format(t.ctx, sqlast.FormatRequest{Category: category, Style: "debug", Node: raw})
	if err != nil {
		return fmt.Errorf("SQL AST formatter: %w", err)
	}
	return fmt.Errorf("%s%s", prefix, text)
}
func identDisplay(v any) string {
	m := astMap(v)
	value := astString(m["value"])
	quote := astString(m["quote_style"])
	if quote == "" {
		return value
	}
	if quote == "[" {
		return "[" + strings.ReplaceAll(value, "]", "]]") + "]"
	}
	return quote + strings.ReplaceAll(value, quote, quote+quote) + quote
}
func (t sqlTranslator) nameDisplay(name any) (string, error) {
	parts := astList(name)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		kind, v := astVariant(part)
		if kind != "Identifier" {
			raw, _ := json.Marshal(name)
			return t.parser.Format(t.ctx, sqlast.FormatRequest{Category: "object_name", Style: "display", Node: raw})
		}
		out = append(out, identDisplay(v))
	}
	return strings.Join(out, "."), nil
}
func (t sqlTranslator) tableName(factor any) (string, error) {
	kind, node := astVariant(factor)
	if kind != "Table" {
		return "", fmt.Errorf("FROM must reference a single collection")
	}
	parts := astList(astMap(node)["name"])
	if len(parts) == 0 {
		return "", fmt.Errorf("missing collection name")
	}
	name, err := t.nameDisplay([]any{parts[len(parts)-1]})
	if err != nil {
		return "", err
	}
	return strings.Trim(strings.Trim(name, `"`), "`"), nil
}
func tableAlias(factor any) *string {
	kind, node := astVariant(factor)
	if kind != "Table" {
		return nil
	}
	alias := astMap(astMap(node)["alias"])
	if alias == nil {
		return nil
	}
	value := astString(astMap(alias["name"])["value"])
	return &value
}
func translateSQL(ctx context.Context, parser sqlast.Parser, sql string) (string, error) {
	if parser == nil {
		return "", fmt.Errorf("MongoDB SQL translation requires the source SQL AST adapter")
	}
	document, err := parser.Parse(ctx, sqlast.Generic, sql)
	if err != nil {
		return "", fmt.Errorf("SQL parse error: %w", err)
	}
	if len(document.Statements) != 1 {
		return "", fmt.Errorf("expected a single SELECT statement")
	}
	statement := document.Statements[0]
	if statement.Kind != "Query" {
		return "", fmt.Errorf("only SELECT statements translate to Mongo")
	}
	decoder := json.NewDecoder(strings.NewReader(string(statement.Node)))
	decoder.UseNumber()
	var query map[string]any
	if err = decoder.Decode(&query); err != nil {
		return "", err
	}
	kind, node := astVariant(query["body"])
	if kind != "Select" {
		return "", fmt.Errorf("UNION/set queries are not supported")
	}
	selectNode := astMap(node)
	from := astList(selectNode["from"])
	if len(from) != 1 {
		return "", fmt.Errorf("SQL→Mongo supports a single base collection")
	}
	if selectNode["distinct"] != nil {
		return "", fmt.Errorf("DISTINCT is not supported; use Mongo distinct or aggregate")
	}
	if query["with"] != nil || query["fetch"] != nil || len(astList(query["locks"])) > 0 {
		return "", fmt.Errorf("WITH, FETCH and locking clauses are not supported")
	}
	if selectNode["having"] != nil {
		return "", fmt.Errorf("HAVING is not supported")
	}
	t := sqlTranslator{ctx: ctx, parser: parser, base: map[string]bool{}}
	table := astMap(from[0])
	base, err := t.tableName(table["relation"])
	if err != nil {
		return "", err
	}
	t.base[base] = true
	if alias := tableAlias(table["relation"]); alias != nil {
		t.base[*alias] = true
	}
	joins := astList(table["joins"])
	if len(joins) > 0 {
		return t.joinQuery(base, joins, selectNode, query)
	}
	filter := any(object())
	if selectNode["selection"] != nil {
		filter, err = t.filter(selectNode["selection"])
		if err != nil {
			return "", err
		}
	}
	sort, err := t.order(query)
	if err != nil {
		return "", err
	}
	limit, err := t.limit(query)
	if err != nil {
		return "", err
	}
	keys, err := t.groupKeys(selectNode["group_by"])
	if err != nil {
		return "", err
	}
	items := astList(selectNode["projection"])
	if len(keys) > 0 {
		stages, err := t.stages(filter, items, keys, true, sort, limit)
		if err != nil {
			return "", err
		}
		return "db." + base + ".aggregate(" + compactSQL(stages) + ")", nil
	}
	if t.countStarOnly(items) {
		return "db." + base + ".countDocuments(" + compactSQL(filter) + ")", nil
	}
	if t.hasAggregate(items) {
		stages, err := t.stages(filter, items, nil, true, sort, limit)
		if err != nil {
			return "", err
		}
		return "db." + base + ".aggregate(" + compactSQL(stages) + ")", nil
	}
	projection, err := t.projection(items)
	if err != nil {
		return "", err
	}
	out := "db." + base + ".find(" + compactSQL(filter)
	if projection != nil {
		out += ", " + compactSQL(projection)
	}
	out += ")"
	if sort != nil {
		out += ".sort(" + compactSQL(sort) + ")"
	}
	if limit != nil {
		out += fmt.Sprintf(".limit(%d)", *limit)
	}
	return out, nil
}
func (t sqlTranslator) field(expr any) (string, error) {
	kind, node := astVariant(expr)
	switch kind {
	case "Identifier":
		return astString(astMap(node)["value"]), nil
	case "CompoundIdentifier":
		parts := astList(node)
		names := make([]string, 0, len(parts))
		for _, part := range parts {
			names = append(names, astString(astMap(part)["value"]))
		}
		if len(names) >= 2 && t.base[names[0]] {
			names = names[1:]
		}
		return strings.Join(names, "."), nil
	case "Nested":
		return t.field(node)
	default:
		return "", fmt.Errorf("expected a column reference")
	}
}
func qualified(expr any) (*string, string, error) {
	kind, node := astVariant(expr)
	switch kind {
	case "Identifier":
		return nil, astString(astMap(node)["value"]), nil
	case "CompoundIdentifier":
		parts := astList(node)
		if len(parts) >= 2 {
			q := astString(astMap(parts[0])["value"])
			fields := []string{}
			for _, p := range parts[1:] {
				fields = append(fields, astString(astMap(p)["value"]))
			}
			return &q, strings.Join(fields, "."), nil
		}
	case "Nested":
		return qualified(node)
	}
	return nil, "", fmt.Errorf("JOIN ON operands must be column references")
}
func (t sqlTranslator) local(q *string, field string) string {
	if q == nil || t.base[*q] {
		return field
	}
	return *q + "." + field
}
func (t sqlTranslator) equiOn(expr any, alias string) (string, string, error) {
	kind, node := astVariant(expr)
	m := astMap(node)
	if kind != "BinaryOp" || astString(m["op"]) != "Eq" {
		return "", "", fmt.Errorf("JOIN ON must be a single <field> = <field> equality")
	}
	lq, lf, err := qualified(m["left"])
	if err != nil {
		return "", "", err
	}
	rq, rf, err := qualified(m["right"])
	if err != nil {
		return "", "", err
	}
	if rq != nil && *rq == alias {
		return t.local(lq, lf), rf, nil
	}
	if lq != nil && *lq == alias {
		return t.local(rq, rf), lf, nil
	}
	return "", "", fmt.Errorf("JOIN ON must reference the joined collection (e.g. base.x = joined.y)")
}
func (t sqlTranslator) joinQuery(base string, joins []any, selectNode, query map[string]any) (string, error) {
	pipeline := []any{}
	for _, raw := range joins {
		join := astMap(raw)
		collection, err := t.tableName(join["relation"])
		if err != nil {
			return "", err
		}
		alias := collection
		if value := tableAlias(join["relation"]); value != nil {
			alias = *value
		}
		op, constraint := astVariant(join["join_operator"])
		leftOuter := false
		switch op {
		case "Inner", "Join":
		case "Left", "LeftOuter":
			leftOuter = true
		default:
			return "", fmt.Errorf("only INNER and LEFT JOIN translate to Mongo ($lookup)")
		}
		kind, on := astVariant(constraint)
		if kind != "On" {
			return "", fmt.Errorf("JOIN must use an ON <field> = <field> condition")
		}
		local, foreign, err := t.equiOn(on, alias)
		if err != nil {
			return "", err
		}
		pipeline = append(pipeline, object("$lookup", object("from", collection, "localField", local, "foreignField", foreign, "as", alias)))
		if leftOuter {
			pipeline = append(pipeline, object("$unwind", object("path", "$"+alias, "preserveNullAndEmptyArrays", true)))
		} else {
			pipeline = append(pipeline, object("$unwind", "$"+alias))
		}
	}
	filter := any(object())
	var err error
	if selectNode["selection"] != nil {
		filter, err = t.filter(selectNode["selection"])
		if err != nil {
			return "", err
		}
	}
	sort, err := t.order(query)
	if err != nil {
		return "", err
	}
	limit, err := t.limit(query)
	if err != nil {
		return "", err
	}
	keys, err := t.groupKeys(selectNode["group_by"])
	if err != nil {
		return "", err
	}
	items := astList(selectNode["projection"])
	stages, err := t.stages(filter, items, keys, len(keys) > 0 || t.hasAggregate(items), sort, limit)
	if err != nil {
		return "", err
	}
	pipeline = append(pipeline, stages...)
	return "db." + base + ".aggregate(" + compactSQL(pipeline) + ")", nil
}
func mergeAnd(left, right any) any {
	a, aok := left.(jsonObject)
	b, bok := right.(jsonObject)
	if aok && bok {
		keys := map[string]bool{}
		for _, f := range a {
			keys[f.Key] = true
		}
		collision := false
		for _, f := range b {
			collision = collision || keys[f.Key]
		}
		if !collision {
			result := append(jsonObject{}, a...)
			return append(result, b...)
		}
	}
	return object("$and", []any{left, right})
}
func (t sqlTranslator) filter(expr any) (any, error) {
	kind, node := astVariant(expr)
	m := astMap(node)
	switch kind {
	case "Nested":
		return t.filter(node)
	case "UnaryOp":
		if astString(m["op"]) == "Not" {
			inner, err := t.filter(m["expr"])
			if err != nil {
				return nil, err
			}
			return object("$nor", []any{inner}), nil
		}
	case "BinaryOp":
		op := astString(m["op"])
		if op == "And" || op == "Or" {
			left, err := t.filter(m["left"])
			if err != nil {
				return nil, err
			}
			right, err := t.filter(m["right"])
			if err != nil {
				return nil, err
			}
			if op == "And" {
				return mergeAnd(left, right), nil
			}
			return object("$or", []any{left, right}), nil
		}
		operators := map[string]string{"Eq": "", "NotEq": "$ne", "Gt": "$gt", "GtEq": "$gte", "Lt": "$lt", "LtEq": "$lte"}
		mongoOp, ok := operators[op]
		if !ok {
			return nil, t.unsupported("unsupported operator: ", "binary_operator", m["op"])
		}
		field, err := t.field(m["left"])
		if err != nil {
			return nil, err
		}
		value, err := t.value(m["right"])
		if err != nil {
			return nil, err
		}
		if op == "Eq" {
			return object(field, value), nil
		}
		return object(field, object(mongoOp, value)), nil
	case "IsNull", "IsNotNull":
		field, err := t.field(node)
		if err != nil {
			return nil, err
		}
		if kind == "IsNull" {
			return object(field, nil), nil
		}
		return object(field, object("$ne", nil)), nil
	case "InList":
		values := []any{}
		for _, item := range astList(m["list"]) {
			v, err := t.value(item)
			if err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		field, err := t.field(m["expr"])
		if err != nil {
			return nil, err
		}
		op := "$in"
		if astBool(m["negated"]) {
			op = "$nin"
		}
		return object(field, object(op, values)), nil
	case "Between":
		field, err := t.field(m["expr"])
		if err != nil {
			return nil, err
		}
		low, err := t.value(m["low"])
		if err != nil {
			return nil, err
		}
		high, err := t.value(m["high"])
		if err != nil {
			return nil, err
		}
		if astBool(m["negated"]) {
			return object("$or", []any{object(field, object("$lt", low)), object(field, object("$gt", high))}), nil
		}
		return object(field, object("$gte", low, "$lte", high)), nil
	case "Like":
		field, err := t.field(m["expr"])
		if err != nil {
			return nil, err
		}
		pattern, err := t.value(m["pattern"])
		if err != nil {
			return nil, err
		}
		s, ok := pattern.(string)
		if !ok {
			return nil, fmt.Errorf("LIKE pattern must be a string")
		}
		condition := any(object("$regex", likeToRegex(s), "$options", "i"))
		if astBool(m["negated"]) {
			condition = object("$not", condition)
		}
		return object(field, condition), nil
	}
	return nil, t.unsupported("unsupported WHERE expression: ", "expr", expr)
}
func likeToRegex(pattern string) string {
	var b strings.Builder
	b.WriteByte('^')
	for _, c := range pattern {
		switch c {
		case '%':
			b.WriteString(".*")
		case '_':
			b.WriteByte('.')
		case '.', '*', '+', '?', '(', ')', '[', ']', '{', '}', '^', '$', '|', '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('$')
	return b.String()
}
func (t sqlTranslator) value(expr any) (any, error) {
	kind, node := astVariant(expr)
	switch kind {
	case "Value":
		return t.literal(astMap(node)["value"])
	case "Identifier":
		return astString(astMap(node)["value"]), nil
	case "UnaryOp":
		m := astMap(node)
		if astString(m["op"]) == "Minus" {
			value, err := t.value(m["expr"])
			if err != nil {
				return nil, err
			}
			n, ok := value.(json.Number)
			if !ok {
				return nil, fmt.Errorf("unary minus on non-number")
			}
			if integer, err := n.Int64(); err == nil {
				return json.Number(strconv.FormatInt(-integer, 10)), nil
			}
			f, err := n.Float64()
			if err != nil {
				return nil, fmt.Errorf("bad numeric literal")
			}
			text := strconv.FormatFloat(-f, 'g', -1, 64)
			if !strings.ContainsAny(text, ".eE") {
				text += ".0"
			}
			return serdejson.NormalizeNumber(text)
		}
	}
	return nil, t.unsupported("unsupported value expression: ", "expr", expr)
}
func (t sqlTranslator) literal(value any) (any, error) {
	kind, node := astVariant(value)
	switch kind {
	case "Number":
		parts := astList(node)
		text := ""
		if len(parts) > 0 {
			text = astString(parts[0])
		}
		number, err := serdejson.NormalizeNumber(text)
		if err != nil {
			return nil, fmt.Errorf("bad number literal: %s", text)
		}
		return number, nil
	case "SingleQuotedString", "DoubleQuotedString":
		return astString(node), nil
	case "Boolean":
		return astBool(node), nil
	case "Null":
		return nil, nil
	default:
		return nil, t.unsupported("unsupported literal: ", "value", value)
	}
}
func (t sqlTranslator) order(query map[string]any) (any, error) {
	if query["order_by"] == nil {
		return nil, nil
	}
	kind, node := astVariant(astMap(query["order_by"])["kind"])
	if kind == "All" {
		return nil, fmt.Errorf("ORDER BY ALL is not supported")
	}
	out := jsonObject{}
	for _, raw := range astList(node) {
		entry := astMap(raw)
		direction := 1
		if astString(astMap(entry["options"])["sort"]) == "Desc" {
			direction = -1
		}
		field, err := t.field(entry["expr"])
		if err != nil {
			return nil, err
		}
		out.set(field, direction)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
func (t sqlTranslator) limit(query map[string]any) (*int64, error) {
	if query["limit_clause"] == nil {
		return nil, nil
	}
	kind, node := astVariant(query["limit_clause"])
	m := astMap(node)
	if kind != "LimitOffset" || m["limit"] == nil || m["offset"] != nil || len(astList(m["limit_by"])) > 0 {
		return nil, fmt.Errorf("OFFSET, LIMIT BY and LIMIT ALL are not supported")
	}
	value, err := t.value(m["limit"])
	if err != nil {
		return nil, err
	}
	number, ok := value.(json.Number)
	if !ok {
		return nil, fmt.Errorf("LIMIT must be an integer")
	}
	n, err := number.Int64()
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("SQL LIMIT must be a positive integer; LIMIT 0 is not supported")
	}
	return &n, nil
}
func selectExpr(item any) (any, *string, bool) {
	kind, node := astVariant(item)
	switch kind {
	case "UnnamedExpr":
		return node, nil, true
	case "ExprWithAlias":
		m := astMap(node)
		alias := astString(astMap(m["alias"])["value"])
		return m["expr"], &alias, true
	default:
		return nil, nil, false
	}
}
func (t sqlTranslator) functionName(function map[string]any) string {
	name, err := t.nameDisplay(function["name"])
	if err != nil {
		return ""
	}
	return strings.ToLower(name)
}
func (t sqlTranslator) countStar(expr any) bool {
	kind, node := astVariant(expr)
	if kind != "Function" {
		return false
	}
	f := astMap(node)
	if t.functionName(f) != "count" || f["over"] != nil || f["filter"] != nil || len(astList(f["within_group"])) > 0 {
		return false
	}
	kind, node = astVariant(f["args"])
	if kind != "List" {
		return false
	}
	list := astMap(node)
	args := astList(list["args"])
	if len(args) != 1 || list["duplicate_treatment"] != nil || len(astList(list["clauses"])) > 0 {
		return false
	}
	kind, node = astVariant(args[0])
	return kind == "Unnamed" && node == "Wildcard"
}
func (t sqlTranslator) countStarOnly(items []any) bool {
	if len(items) != 1 {
		return false
	}
	kind, node := astVariant(items[0])
	return kind == "UnnamedExpr" && t.countStar(node)
}
func (t sqlTranslator) hasAggregate(items []any) bool {
	for _, item := range items {
		expr, _, ok := selectExpr(item)
		if !ok {
			continue
		}
		kind, node := astVariant(expr)
		if kind == "Function" {
			switch t.functionName(astMap(node)) {
			case "count", "sum", "avg", "min", "max":
				return true
			}
		}
	}
	return false
}
func (t sqlTranslator) projection(items []any) (any, error) {
	for _, item := range items {
		kind, _ := astVariant(item)
		if kind == "Wildcard" || kind == "QualifiedWildcard" {
			return nil, nil
		}
	}
	out := jsonObject{}
	for _, item := range items {
		expr, alias, ok := selectExpr(item)
		if !ok {
			return nil, fmt.Errorf("unsupported SELECT item")
		}
		field, err := t.field(expr)
		if err != nil {
			return nil, err
		}
		if alias != nil {
			out.set(*alias, "$"+field)
		} else {
			out.set(field, 1)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
func (t sqlTranslator) groupKeys(group any) ([]string, error) {
	kind, node := astVariant(group)
	if kind == "All" {
		return nil, fmt.Errorf("GROUP BY ALL is not supported")
	}
	keys := []string{}
	parts := astList(node)
	if len(parts) == 0 {
		return keys, nil
	}
	for _, expr := range astList(parts[0]) {
		field, err := t.field(expr)
		if err != nil {
			return nil, err
		}
		keys = append(keys, field)
	}
	return keys, nil
}
func (t sqlTranslator) stages(filter any, items []any, keys []string, aggregate bool, sort any, limit *int64) ([]any, error) {
	stages := []any{}
	if fields, ok := filter.(jsonObject); ok && len(fields) > 0 {
		stages = append(stages, object("$match", filter))
	}
	if aggregate {
		group, err := t.groupStage(items, keys)
		if err != nil {
			return nil, err
		}
		stages = append(stages, group)
	} else {
		projection, err := t.projection(items)
		if err != nil {
			return nil, err
		}
		if projection != nil {
			stages = append(stages, object("$project", projection))
		}
	}
	if sort != nil {
		stages = append(stages, object("$sort", sort))
	}
	if limit != nil {
		stages = append(stages, object("$limit", *limit))
	}
	return stages, nil
}
func (t sqlTranslator) groupStage(items []any, keys []string) (any, error) {
	var id any
	if len(keys) == 1 {
		id = "$" + keys[0]
	} else if len(keys) > 1 {
		m := jsonObject{}
		for _, key := range keys {
			m.set(key, "$"+key)
		}
		id = m
	}
	group := object("_id", id)
	for _, item := range items {
		expr, alias, ok := selectExpr(item)
		if !ok {
			return nil, fmt.Errorf("unsupported SELECT item in aggregate")
		}
		field, err := t.field(expr)
		if err == nil {
			isGroup := false
			for _, key := range keys {
				isGroup = isGroup || field == key
			}
			if isGroup {
				continue
			}
		}
		name, acc, err := t.accumulator(expr, alias)
		if err != nil {
			return nil, err
		}
		group.set(name, acc)
	}
	return object("$group", group), nil
}
func (t sqlTranslator) firstFunctionField(f map[string]any) *string {
	kind, node := astVariant(f["args"])
	if kind != "List" {
		return nil
	}
	for _, arg := range astList(astMap(node)["args"]) {
		kind, node := astVariant(arg)
		if kind != "Unnamed" {
			continue
		}
		kind, node = astVariant(node)
		if kind == "Expr" {
			if field, err := t.field(node); err == nil {
				return &field
			}
		}
	}
	return nil
}
func (t sqlTranslator) accumulator(expr any, alias *string) (string, any, error) {
	kind, node := astVariant(expr)
	if kind != "Function" {
		return "", nil, fmt.Errorf("non-aggregated column must appear in GROUP BY")
	}
	f := astMap(node)
	name := t.functionName(f)
	if f["over"] != nil || f["filter"] != nil || len(astList(f["within_group"])) > 0 {
		return "", nil, fmt.Errorf("window/filtered/ordered aggregates are not supported")
	}
	if kind, list := astVariant(f["args"]); kind == "List" {
		m := astMap(list)
		if m["duplicate_treatment"] != nil || len(astList(m["args"])) != 1 || len(astList(m["clauses"])) > 0 {
			return "", nil, fmt.Errorf("aggregate modifiers require native Mongo aggregation")
		}
	}
	field := t.firstFunctionField(f)
	if field == nil && !(name == "count" && t.countStar(expr)) {
		return "", nil, fmt.Errorf("aggregate requires a field, or COUNT(*)")
	}
	fieldRef := "$"
	if field != nil {
		fieldRef += *field
	}
	var value any
	op := ""
	switch name {
	case "count":
		op = "$sum"
		value = 1
		if field != nil {
			value = object("$cond", []any{object("$ne", []any{object("$ifNull", []any{fieldRef, nil}), nil}), 1, 0})
		}
	case "sum", "avg", "min", "max":
		op = "$" + name
		value = fieldRef
	default:
		return "", nil, fmt.Errorf("unsupported aggregate: %s", name)
	}
	output := name
	if alias != nil {
		output = *alias
	} else if name != "count" {
		suffix := "value"
		if field != nil {
			suffix = *field
		}
		output = name + "_" + suffix
	}
	return output, object(op, value), nil
}
