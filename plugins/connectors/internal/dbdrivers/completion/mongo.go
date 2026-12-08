package completion

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
)

type MongoExpect uint8

const (
	MongoAny MongoExpect = iota
	MongoCollection
	MongoMethod
	MongoField
)

type MongoContext struct {
	Expect     MongoExpect
	Collection *string
	PathPrefix string
}

func trailingPath(s string) string {
	i := len(s)
	for i > 0 && (ident(s[i-1]) || s[i-1] == '.') {
		i--
	}
	return s[i:]
}
func AnalyzeMongo(prefix string) MongoContext {
	ctx := MongoContext{}
	for i := 0; i < len(prefix); {
		if (i == 0 || !ident(prefix[i-1])) && strings.HasPrefix(prefix[i:], "db.") {
			j := i + 3
			start := j
			for j < len(prefix) && ident(prefix[j]) {
				j++
			}
			if j > start && j < len(prefix) && prefix[j] == '.' {
				name := prefix[start:j]
				ctx.Collection = &name
			}
			i = j
		} else {
			i++
		}
	}
	type frame struct {
		ch    byte
		colon bool
	}
	stack := []frame{}
	for i := 0; i < len(prefix); {
		c := prefix[i]
		switch c {
		case '\'', '"', '`':
			i = skipQuoted(prefix, i, c, false)
			continue
		case '/':
			if strings.HasPrefix(prefix[i:], "//") {
				for i < len(prefix) && prefix[i] != '\n' {
					i++
				}
				continue
			}
		case '(', '[', '{':
			stack = append(stack, frame{ch: c})
		case ')', ']', '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case ':':
			if len(stack) > 0 && stack[len(stack)-1].ch == '{' {
				stack[len(stack)-1].colon = true
			}
		case ',':
			if len(stack) > 0 && stack[len(stack)-1].ch == '{' {
				stack[len(stack)-1].colon = false
			}
		}
		i++
	}
	insideArgs := false
	for _, f := range stack {
		if f.ch == '(' {
			insideArgs = true
		}
	}
	if len(stack) > 0 && stack[len(stack)-1].ch == '{' && !stack[len(stack)-1].colon && insideArgs && ctx.Collection != nil {
		ctx.Expect = MongoField
		ctx.PathPrefix = trailingPath(prefix)
		return ctx
	}
	if len(stack) == 0 {
		if rest, ok := strings.CutPrefix(trailingPath(prefix), "db."); ok {
			switch strings.Count(rest, ".") {
			case 0:
				ctx.Expect = MongoCollection
			case 1:
				ctx.Expect = MongoMethod
			}
		}
	}
	return ctx
}
func pushMongoFields(out *[]model.CompletionItem, fields []model.FieldSnap, quoteDotted bool) {
	rank := int32(0)
	for _, f := range fields {
		score := int32(40)
		if f.Rank != model.RankPlain {
			score = 95 - rank
			rank++
		}
		i := item(f.Name, model.CompletionField, score, fieldDetail(f))
		if quoteDotted && strings.Contains(f.Name, ".") {
			text := "\"" + f.Name + "\""
			i.InsertText = &text
		}
		*out = append(*out, i)
	}
}
func pushCollections(out *[]model.CompletionItem, collections []string) {
	for _, c := range collections {
		*out = append(*out, item(c, model.CompletionCollection, 60, nil))
	}
}
func pushMongoFunctions(out *[]model.CompletionItem, functions []Function, kind model.CompletionKind, score int32) {
	for _, f := range functions {
		d := f.Signature
		*out = append(*out, item(f.Name, kind, score, &d))
	}
}
func AssembleMongo(ctx MongoContext, collections []string, fields []model.FieldSnap, operators, methods []Function) []model.CompletionItem {
	out := []model.CompletionItem{}
	switch ctx.Expect {
	case MongoCollection:
		pushCollections(&out, collections)
	case MongoMethod:
		pushMongoFunctions(&out, methods, model.CompletionCommand, 55)
	case MongoField:
		pushMongoFields(&out, fields, true)
		pushMongoFunctions(&out, operators, model.CompletionOperator, 0)
	default:
		pushMongoFunctions(&out, operators, model.CompletionOperator, 0)
		pushMongoFunctions(&out, methods, model.CompletionCommand, 55)
		pushCollections(&out, collections)
	}
	return out
}
func AssembleMongoSQL(ctx SQLContext, collections []string, fields []model.FieldSnap, keywords []string, functions []Function) []model.CompletionItem {
	out := []model.CompletionItem{}
	switch ctx.Expect {
	case ExpectTable:
		pushCollections(&out, collections)
		pushKeywords(&out, keywords)
	case ExpectColumn:
		pushMongoFields(&out, fields, false)
		pushFunctions(&out, functions)
		pushKeywords(&out, keywords)
	default:
		pushKeywords(&out, keywords)
		pushFunctions(&out, functions)
		pushCollections(&out, collections)
	}
	return out
}
