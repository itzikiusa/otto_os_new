package mcpstdio

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestToolsCredentialsEnvWinsWithoutFileFieldMerge(t *testing.T) {
	options, _ := serverOptions(t, map[string]string{
		"OTTO_MCP_TOKEN": " synthetic token ", "OTTO_MCP_BASE": " http://local.example/ ",
		"OTTO_SESSION_ID": " s1 ", "OTTO_WORKSPACE_ID": " \n", "OTTO_SESSION_SOURCE": "assistant", "OTTO_MCP_PROFILES": "database, issues",
		"OTTO_MCP_CONFIG": "/must-not-read",
	})
	options.Args = []string{"--config", "/also-must-not-read"}
	options.ReadFile = func(string) ([]byte, error) {
		t.Fatal("env token must take precedence over file identity")
		return nil, io.ErrUnexpectedEOF
	}
	got, err := loadCredentials(options)
	if err != nil {
		t.Fatal(err)
	}
	if got.token != " synthetic token " || got.base == nil || *got.base != " http://local.example/ " || got.sessionID == nil || *got.sessionID != " s1 " || got.workspaceID != nil || got.source == nil || *got.source != "assistant" || got.profiles == nil || *got.profiles != "database, issues" {
		t.Fatalf("credential metadata lost source whitespace/default distinction")
	}
}

func TestToolsCredentialsFileSourceShapesAndNoWorkspaceFence(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"full", `{"token":"fixture","base":"http://127.0.0.1:1234","session_id":"s","workspace_id":"w","source":"vault-review","profiles":"database,issues"}`, true},
		{"whitespace", `{"token":" ","base":" ","session_id":" ","workspace_id":" ","source":" ","profiles":" "}`, true},
		{"wrong-optional-types", `{"token":"fixture","base":7,"session_id":[],"workspace_id":null,"source":true,"profiles":{}}`, true},
		{"duplicate-last", `{"token":"first","token":"fixture"}`, true},
		{"missing", `{}`, false}, {"empty", `{"token":""}`, false}, {"wrong-token", `{"token":12}`, false}, {"scalar", `12`, false}, {"array", `[]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, _ := serverOptions(t, map[string]string{"OTTO_MCP_TOKEN": "", "OTTO_MCP_CONFIG": "/outside/root/../private-creds"})
			options.ReadFile = func(path string) ([]byte, error) {
				if path != "/outside/root/../private-creds" {
					t.Fatalf("caller path rewritten/fenced %s", path)
				}
				return []byte(tc.body), nil
			}
			got, err := loadCredentials(options)
			if !tc.valid {
				if err == nil || err.Error() != "creds file has no `token`" {
					t.Fatalf("missing token error=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.token == "" {
				t.Fatal("token missing")
			}
			if tc.name == "wrong-optional-types" && (got.base != nil || got.sessionID != nil || got.workspaceID != nil || got.source != nil || got.profiles != nil) {
				t.Fatal("wrong optional type must be absent")
			}
			if tc.name == "whitespace" && (got.base == nil || *got.base != " " || got.workspaceID == nil) {
				t.Fatal("file strings only filter empty, unlike env")
			}
			if tc.name == "duplicate-last" && got.token != "fixture" {
				t.Fatal("source last duplicate value lost")
			}
		})
	}
}

func TestToolsCredentialsConfigArgumentPrecedenceAndFailures(t *testing.T) {
	for _, tc := range []struct {
		args []string
		env  string
		want *string
	}{
		{nil, "env", ptrString("env")}, {[]string{"--config", "flag"}, "env", ptrString("flag")},
		{[]string{"--config=equals"}, "env", ptrString("equals")}, {[]string{"--config="}, "env", ptrString("")},
		{[]string{"--config"}, "env", nil}, {nil, "", nil}, {nil, "  ", ptrString("  ")},
	} {
		options, _ := serverOptions(t, map[string]string{"OTTO_MCP_CONFIG": tc.env})
		options.Args = tc.args
		got := toolsConfigPath(options)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Fatalf("config precedence got%v want%v", got, tc.want)
		}
	}
	options, _ := serverOptions(t, nil)
	if _, err := loadCredentials(options); err == nil || err.Error() != "no OTTO_MCP_TOKEN and no --config/OTTO_MCP_CONFIG creds file (the first-party tools require a per-session token)" {
		t.Fatalf("no credentials=%v", err)
	}
	options.Args = []string{"--config", "synthetic-path"}
	sentinel := errors.New("synthetic denied")
	options.ReadFile = func(string) ([]byte, error) { return nil, sentinel }
	if _, err := loadCredentials(options); err == nil || err.Error() != "read creds synthetic-path: synthetic denied" {
		t.Fatalf("read error=%v", err)
	}
	options.ReadFile = func(string) ([]byte, error) { return []byte("{"), nil }
	if _, err := loadCredentials(options); err == nil || !strings.HasPrefix(err.Error(), "parse creds: ") {
		t.Fatalf("parse error=%v", err)
	}
	options.ReadFile = func(string) ([]byte, error) { return []byte{0xff}, nil }
	if _, err := loadCredentials(options); err == nil || err.Error() != "read creds synthetic-path: stream did not contain valid UTF-8" {
		t.Fatalf("UTF8 read error=%v", err)
	}
}
