package mongodb

import (
	"fmt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"strconv"
	"strings"
)

type parsedCommand struct {
	Collection, Op                                            string
	Filter, Projection, Sort, Update, IndexKeys, IndexOptions bson.D
	Limit                                                     *int64
	Pipeline, Documents                                       []bson.D
	IndexName                                                 *string
	DistinctField                                             string
	Explain                                                   bool
}

func cleanStatement(raw string) string {
	s := strings.TrimSpace(raw)
	for {
		if strings.HasPrefix(s, "//") {
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = strings.TrimLeft(s[i+1:], " \t\r\n")
			} else {
				return ""
			}
		} else if strings.HasPrefix(s, "/*") {
			if i := strings.Index(s[2:], "*/"); i >= 0 {
				s = strings.TrimLeft(s[i+4:], " \t\r\n")
			} else {
				return ""
			}
		} else {
			return strings.TrimSpace(s)
		}
	}
}
func splitStatements(input string) []string {
	out := []string{}
	start, depth := 0, 0
	var quote byte
	for i := 0; i < len(input); {
		c := input[i]
		if quote != 0 {
			if c == '\\' {
				i += 2
				continue
			}
			if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if strings.HasPrefix(input[i:], "//") {
			i += 2
			for i < len(input) && input[i] != '\n' {
				i++
			}
			continue
		}
		if strings.HasPrefix(input[i:], "/*") {
			i += 2
			for i < len(input) && !strings.HasPrefix(input[i:], "*/") {
				i++
			}
			i += 2
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			depth--
		case ';':
			if depth <= 0 {
				if s := cleanStatement(input[start:i]); s != "" {
					out = append(out, s)
				}
				start = i + 1
			}
		}
		i++
	}
	if s := cleanStatement(input[start:]); s != "" {
		out = append(out, s)
	}
	return out
}
func splitTopLevelArgs(input string) []string {
	parts := []string{}
	start, depth := 0, 0
	var quote byte
	escaped := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, input[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, input[start:])
}
func extractBalanced(input string) (string, string, error) {
	if !strings.HasPrefix(input, "(") {
		return "", "", fmt.Errorf("expected '('")
	}
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 {
				return input[1:i], input[i+1:], nil
			}
		}
	}
	return "", "", fmt.Errorf("unbalanced parentheses in statement")
}
func skipMongoTrivia(s string) (string, error) {
	for {
		s = strings.TrimLeft(s, " \r\n\t")
		if strings.HasPrefix(s, "//") {
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
			} else {
				return "", nil
			}
		} else if strings.HasPrefix(s, "/*") {
			if i := strings.Index(s[2:], "*/"); i >= 0 {
				s = s[i+4:]
			} else {
				return "", fmt.Errorf("unterminated Mongo block comment")
			}
		} else {
			return s, nil
		}
	}
}
func parseDocArg(arg string) (bson.D, error) {
	v, e := parseValue(strings.TrimSpace(arg))
	if e != nil {
		return nil, e
	}
	return jsonToDocument(v)
}
func parsePipelineArg(arg string) ([]bson.D, error) {
	v, e := parseValue(strings.TrimSpace(arg))
	if e != nil {
		return nil, e
	}
	array, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("aggregate expects an array pipeline")
	}
	out := make([]bson.D, 0, len(array))
	for _, stage := range array {
		doc, e := jsonToDocument(stage)
		if e != nil {
			return nil, e
		}
		out = append(out, doc)
	}
	return out, nil
}
func opFromString(op string) (string, error) {
	switch op {
	case "find", "aggregate", "count", "countDocuments", "distinct", "updateOne", "updateMany", "replaceOne", "insertOne", "insertMany", "deleteOne", "deleteMany", "createIndex", "dropIndex":
		return op, nil
	case "getIndexes", "getIndices", "listIndexes":
		return "getIndexes", nil
	default:
		return "", fmt.Errorf("unsupported op '%s'", op)
	}
}
func parseCommand(raw string) (parsedCommand, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return parsedCommand{}, fmt.Errorf("empty statement")
	}
	var p parsedCommand
	var e error
	if strings.HasPrefix(s, "{") {
		p, e = parseJSONCommand(s)
	} else {
		p, e = parseShorthand(s)
	}
	if e != nil {
		return p, e
	}
	if p.Op == "" {
		return p, fmt.Errorf("could not determine operation (find/aggregate/count/distinct)")
	}
	if p.Collection == "" {
		return p, fmt.Errorf("no collection specified")
	}
	if p.Op == "distinct" {
		if p.DistinctField == "" {
			return p, fmt.Errorf("distinct requires a non-empty string field name")
		}
		if p.Limit != nil || p.Sort != nil || p.Projection != nil {
			return p, fmt.Errorf("distinct returns values, not a cursor; limit/sort/projection are unsupported")
		}
	}
	return p, nil
}
func statementIsReadOnly(statement string) bool {
	p, e := parseCommand(strings.TrimSpace(statement))
	if e != nil {
		return false
	}
	switch p.Op {
	case "find", "count", "countDocuments", "distinct", "getIndexes":
		return true
	case "aggregate":
		for _, stage := range p.Pipeline {
			for _, entry := range stage {
				if entry.Key == "$out" || entry.Key == "$merge" {
					return false
				}
			}
		}
		return true
	default:
		return false
	}
}
func parseJSONCommand(raw string) (parsedCommand, error) {
	p := parsedCommand{}
	value, e := parseValue(raw)
	if e != nil {
		return p, e
	}
	obj, ok := objectMap(value)
	if !ok {
		return p, fmt.Errorf("command must be a JSON object")
	}
	if v, ok := obj["op"]; ok {
		if _, ok = v.(string); !ok {
			return p, fmt.Errorf("command op must be a string, explain a boolean, and pipeline an array")
		}
	}
	if v, ok := obj["explain"]; ok {
		if _, ok = v.(bool); !ok {
			return p, fmt.Errorf("command op must be a string, explain a boolean, and pipeline an array")
		}
	}
	if v, ok := obj["pipeline"]; ok {
		if _, ok = v.([]any); !ok {
			return p, fmt.Errorf("command op must be a string, explain a boolean, and pipeline an array")
		}
	}
	p.Collection, ok = obj["collection"].(string)
	if !ok {
		return p, fmt.Errorf("command missing \"collection\"")
	}
	op, ok := obj["op"].(string)
	if !ok {
		if _, ok = obj["pipeline"]; ok {
			op = "aggregate"
		} else {
			op = "find"
		}
	}
	p.Op, e = opFromString(op)
	if e != nil {
		return p, e
	}
	if strings.HasPrefix(p.Op, "update") || strings.HasPrefix(p.Op, "delete") || p.Op == "replaceOne" {
		if _, ok := objectMap(obj["filter"]); !ok {
			return p, fmt.Errorf("update/delete requires an explicit filter object")
		}
	}
	allowed := map[string]string{"find": "filter projection sort limit", "aggregate": "pipeline", "count": "filter", "countDocuments": "filter", "distinct": "field filter", "updateOne": "filter update", "updateMany": "filter update", "replaceOne": "filter update", "insertOne": "document documents", "insertMany": "document documents", "deleteOne": "filter", "deleteMany": "filter", "createIndex": "index_keys index_options", "dropIndex": "index_name"}
	fields, _ := objectFields(value)
	for _, f := range fields {
		if f.Key != "collection" && f.Key != "op" && f.Key != "explain" && !strings.Contains(" "+allowed[p.Op]+" ", " "+f.Key+" ") {
			return p, fmt.Errorf("unsupported %s option '%s'; use mongosh syntax for additional options", op, f.Key)
		}
	}
	if v, ok := obj["limit"]; ok {
		n, e := ejsonInt64(v, "JSON command limit")
		_, isString := v.(string)
		if e != nil || isString || n < 0 {
			return p, fmt.Errorf("JSON command limit must be a non-negative integer")
		}
		if n > 0 {
			p.Limit = &n
		}
	}
	toDoc := func(key string) (bson.D, error) {
		if obj[key] == nil {
			return nil, nil
		}
		return jsonToDocument(obj[key])
	}
	for _, field := range []struct {
		name string
		dest *bson.D
	}{{"filter", &p.Filter}, {"projection", &p.Projection}, {"sort", &p.Sort}, {"update", &p.Update}, {"index_keys", &p.IndexKeys}, {"index_options", &p.IndexOptions}} {
		*field.dest, e = toDoc(field.name)
		if e != nil {
			return p, e
		}
	}
	if array, ok := obj["pipeline"].([]any); ok {
		p.Pipeline = make([]bson.D, 0, len(array))
		for _, item := range array {
			doc, e := jsonToDocument(item)
			if e != nil {
				return p, e
			}
			p.Pipeline = append(p.Pipeline, doc)
		}
	}
	if array, ok := obj["documents"].([]any); ok {
		p.Documents = make([]bson.D, 0, len(array))
		for _, item := range array {
			doc, e := jsonToDocument(item)
			if e != nil {
				return p, e
			}
			p.Documents = append(p.Documents, doc)
		}
	} else if obj["document"] != nil {
		doc, e := jsonToDocument(obj["document"])
		if e != nil {
			return p, e
		}
		p.Documents = []bson.D{doc}
	}
	if name, ok := obj["index_name"].(string); ok {
		p.IndexName = &name
	}
	p.DistinctField, _ = obj["field"].(string)
	p.Explain, _ = obj["explain"].(bool)
	return p, nil
}
func parseShorthand(raw string) (parsedCommand, error) {
	s := strings.TrimPrefix(raw, "db.")
	head := strings.SplitN(s, "(", 2)[0]
	dot := strings.LastIndexByte(head, '.')
	p := parsedCommand{}
	if dot < 0 {
		return p, fmt.Errorf("expected db.<collection>.<op>(...)")
	}
	p.Collection = strings.TrimSpace(s[:dot])
	cursor := s[dot+1:]
	for strings.TrimSpace(cursor) != "" {
		cursor = strings.TrimLeft(cursor, " \t\r\n")
		paren := strings.IndexByte(cursor, '(')
		if paren < 0 {
			return p, fmt.Errorf("expected method call like find(...)")
		}
		method := strings.TrimSpace(cursor[:paren])
		arg, after, e := extractBalanced(cursor[paren:])
		if e != nil {
			return p, e
		}
		if p.Op != "" {
			allowed := p.Op == "find" && (method == "sort" || method == "limit" || method == "projection" || method == "explain" || method == "count") || p.Op == "aggregate" && method == "explain"
			if !allowed || p.Explain || method == "count" && strings.TrimSpace(arg) != "" {
				return p, fmt.Errorf("unsupported Mongo method chain")
			}
		} else if method == "sort" || method == "limit" || method == "projection" || method == "explain" {
			return p, fmt.Errorf("cursor method requires find or aggregate")
		}
		maxArgs := 1
		switch method {
		case "find", "distinct", "updateOne", "updateMany", "replaceOne", "createIndex":
			maxArgs = 2
		case "explain", "getIndexes", "getIndices":
			maxArgs = 0
		}
		parts := splitTopLevelArgs(arg)
		argc := len(parts)
		if strings.TrimSpace(arg) == "" {
			argc = 0
		}
		if argc > maxArgs {
			return p, fmt.Errorf("Mongo options require mongosh execution")
		}
		switch method {
		case "find":
			p.Op = "find"
			if strings.TrimSpace(parts[0]) != "" {
				p.Filter, e = parseDocArg(parts[0])
			}
			if e == nil && len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
				p.Projection, e = parseDocArg(parts[1])
			}
		case "aggregate":
			p.Op = "aggregate"
			p.Pipeline, e = parsePipelineArg(arg)
		case "distinct":
			v, err := parseValue(strings.TrimSpace(parts[0]))
			if err != nil {
				return p, err
			}
			p.DistinctField, _ = v.(string)
			if p.DistinctField == "" {
				return p, fmt.Errorf("distinct requires a non-empty string field name")
			}
			if len(parts) > 1 {
				p.Filter, e = parseDocArg(parts[1])
			}
			p.Op = "distinct"
		case "count", "countDocuments":
			p.Op = method
			if strings.TrimSpace(arg) != "" {
				p.Filter, e = parseDocArg(arg)
			}
		case "updateOne", "updateMany", "replaceOne":
			p.Op = method
			label := "update"
			second := "update document"
			if method == "replaceOne" {
				label = "replaceOne"
				second = "replacement document"
			}
			if strings.TrimSpace(parts[0]) == "" {
				return p, fmt.Errorf("%s requires a filter", label)
			}
			if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
				return p, fmt.Errorf("%s requires a %s", label, second)
			}
			p.Filter, e = parseDocArg(parts[0])
			if e == nil {
				p.Update, e = parseDocArg(parts[1])
			}
		case "insertOne":
			p.Op = method
			var doc bson.D
			doc, e = parseDocArg(arg)
			if e == nil {
				p.Documents = []bson.D{doc}
			}
		case "insertMany":
			p.Op = method
			p.Documents, e = parsePipelineArg(arg)
		case "deleteOne", "deleteMany":
			if strings.TrimSpace(arg) == "" {
				return p, fmt.Errorf("delete requires an explicit filter")
			}
			p.Op = method
			p.Filter, e = parseDocArg(arg)
		case "createIndex":
			p.Op = method
			if strings.TrimSpace(parts[0]) == "" {
				return p, fmt.Errorf("createIndex requires a key spec")
			}
			p.IndexKeys, e = parseDocArg(parts[0])
			if e == nil && len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
				p.IndexOptions, e = parseDocArg(parts[1])
			}
		case "dropIndex":
			p.Op = method
			v, err := parseValue(strings.TrimSpace(arg))
			if err != nil {
				return p, err
			}
			name, ok := v.(string)
			if !ok {
				return p, fmt.Errorf("dropIndex key documents require mongosh")
			}
			p.IndexName = &name
		case "getIndexes", "getIndices":
			p.Op = "getIndexes"
		case "explain":
			p.Explain = true
		case "limit":
			n, err := strconv.ParseInt(strings.TrimSpace(arg), 10, 64)
			if err != nil {
				return p, fmt.Errorf("limit must be an integer")
			}
			if n < 0 {
				return p, fmt.Errorf("negative single-batch limits require mongosh")
			}
			if n > 0 {
				p.Limit = &n
			} else {
				p.Limit = nil
			}
		case "sort":
			p.Sort, e = parseDocArg(arg)
		case "projection":
			p.Projection, e = parseDocArg(arg)
		default:
			return p, fmt.Errorf("unsupported method '%s'", method)
		}
		if e != nil {
			return p, e
		}
		cursor, e = skipMongoTrivia(after)
		if e != nil {
			return p, e
		}
		if cursor != "" {
			if !strings.HasPrefix(cursor, ".") || strings.TrimSpace(cursor[1:]) == "" {
				return p, fmt.Errorf("expected '.' between Mongo method calls")
			}
			cursor = cursor[1:]
		}
	}
	return p, nil
}
