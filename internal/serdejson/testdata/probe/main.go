// Synthetic differential probe only. This executable is not linked into Otto.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/serdejson"
)

type request struct {
	ID     string `json:"id"`
	Schema string `json:"schema"`
	Bytes  []byte `json:"bytes"`
}

var variants = []string{"connection", "mcp_server", "aws_account", "k8s_cluster"}

func schema(name string) serdejson.Schema {
	s := serdejson.Schema{Name: name}
	switch name {
	case "AccessPolicy":
		return accessSchema()
	case "OnboardRootReq":
		s.Fields = []serdejson.Field{{Name: "password", Kind: serdejson.String, Required: true}, {Name: "display_name", Kind: serdejson.String, Nullable: true}}
	case "LoginReq":
		s.Fields = []serdejson.Field{{Name: "username", Kind: serdejson.String, Required: true}, {Name: "password", Kind: serdejson.String, Required: true}}
	case "CreateApiTokenReq":
		s.Fields = []serdejson.Field{{Name: "label", Kind: serdejson.String, Nullable: true}}
	case "Revision":
		s.Fields = []serdejson.Field{{Name: "revision", Kind: serdejson.Int64, Required: true}}
	case "ValueReq":
		s.Fields = []serdejson.Field{{Name: "value", Kind: serdejson.Value, Required: true}}
	default:
		panic("unknown synthetic schema " + name)
	}
	return s
}
func result(req request) map[string]any {
	var err error
	switch req.Schema {
	case "ResourceKind":
		_, err = serdejson.ParseEnum(req.Bytes, variants)
	case "StringMap":
		_, err = serdejson.ParseStringMap(req.Bytes)
	default:
		_, e := serdejson.Parse(req.Bytes, schema(req.Schema))
		if e != nil {
			err = e
		}
	}
	if err == nil {
		return map[string]any{"category": "ok"}
	}
	var e *serdejson.Error
	if !errors.As(err, &e) {
		panic(err)
	}
	category := "syntax"
	if e.Category == serdejson.Data {
		category = "data"
	}
	return map[string]any{"category": category, "error": e.Error(), "path": e.Path, "line": e.Line, "column": e.Column}
}
func main() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	out := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			panic(err)
		}
		if err := out.Encode(map[string]any{"id": req.ID, "schema": req.Schema, "result": result(req)}); err != nil {
			panic(err)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func accessSchema() serdejson.Schema {
	text := &serdejson.Field{Kind: serdejson.String}
	rule := &serdejson.Schema{Name: "AccessRule", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "subject_kind", Kind: serdejson.Enum, Variants: []string{"user", "group"}, Required: true},
		{Name: "subject_id", Kind: serdejson.String, Required: true},
		{Name: "effect", Kind: serdejson.Enum, Variants: []string{"allow", "deny"}, Required: true},
		{Name: "operations", Kind: serdejson.Array, Element: text, Required: true},
		{Name: "children", Kind: serdejson.Array, Element: text, Nullable: true},
		{Name: "grantable_operations", Kind: serdejson.Array, Element: text, Required: true},
		{Name: "credential_connection_id", Kind: serdejson.String, Nullable: true, Default: true},
	}}
	return serdejson.Schema{Name: "AccessPolicy", Fields: []serdejson.Field{
		{Name: "kind", Kind: serdejson.Enum, Variants: []string{"connection", "mcp_server", "aws_account", "k8s_cluster"}, Required: true},
		{Name: "resource_id", Kind: serdejson.String, Required: true},
		{Name: "mode", Kind: serdejson.Enum, Variants: []string{"legacy", "enforced"}, Required: true},
		{Name: "revision", Kind: serdejson.Int64, Required: true},
		{Name: "rules", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: rule}, Required: true},
	}}
}
