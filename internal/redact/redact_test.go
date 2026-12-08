package redact

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The first four cases map the four Rust tests in otto-core/src/redact.rs.
func TestRedactText(t *testing.T) {
	cases := []struct {
		name, input, want string
		hits              []RedactionHit
	}{
		{"plain_text_passes_through", "the quick brown fox jumps over 3 lazy dogs", "the quick brown fox jumps over 3 lazy dogs", []RedactionHit{}},
		{"redacts_jwt_and_email_and_bearer", "auth Bearer abcdef123456 token eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig mail a.b@example.com", "auth Bearer [redacted] token [redacted] mail [redacted]", []RedactionHit{{"bearer", 1}, {"email", 1}, {"jwt", 1}}},
		{"redacts_aws_key_and_pem", "key AKIAIOSFODNN7EXAMPLE then\n-----BEGIN RSA PRIVATE KEY-----\nMIIBjunk\n-----END RSA PRIVATE KEY-----\ntail", "key [redacted] then\n[redacted]\ntail", []RedactionHit{{"aws_key", 1}, {"private_key", 1}}},
		{"whitespace_and_punctuation", "\t(\"a.b@example.com\"),\r\n Bearer\u00a0[abcdefgh];\u0085tail", "\t(\"[redacted]\"),\r\n Bearer\u00a0[[redacted]];\u0085tail", []RedactionHit{{"bearer", 1}, {"email", 1}}},
		{"bearer_exact_case_and_immediate_word", "BEARER abcdefgh Bearer short abcdefgh bearer abcdefgh", "BEARER abcdefgh Bearer short abcdefgh bearer [redacted]", []RedactionHit{{"bearer", 1}}},
		{"classification_precedence", "Bearer eyJabcdefghijklmnopqrstu Bearer AKIAIOSFODNN7EXAMPLE Bearer x@y.com", "Bearer [redacted] Bearer [redacted] Bearer [redacted]", []RedactionHit{{"aws_key", 1}, {"email", 1}, {"jwt", 1}}},
		{"jwt_boundaries", "eyJabcdefghijklmnopq eyJabcdefghijklmnopqr eyJabcdefghij!klmnopqrs", "eyJabcdefghijklmnopq [redacted] eyJabcdefghij!klmnopqrs", []RedactionHit{{"jwt", 1}}},
		{"aws_boundaries", "AKIAIOSFODNN7EXAMPL AKIAIOSFODNN7EXAMPLE0 AKIAiosfodnn7example ASIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPL AKIAIOSFODNN7EXAMPLE0 AKIAiosfodnn7example ASIAIOSFODNN7EXAMPLE", []RedactionHit{}},
		{"email_heuristic", "a@b.c a..b@c..d a@.b.c a@b.c. @b.c a@b a@b_c.d ü@b.c a@bü.c", "[redacted] [redacted] a@.b.c a@b.c. @b.c a@b a@b_c.d ü@b.c a@bü.c", []RedactionHit{{"email", 2}}},
		{"unmatched_pem_still_word_scanned", "-----BEGIN KEY-----\na@b.c", "-----BEGIN KEY-----\n[redacted]", []RedactionHit{{"email", 1}}},
		{"pem_eats_closing_line", "before -----BEGIN arbitrary\nsecret\n-----END arbitrary----- ignored a@b.c\nafter", "before [redacted]\nafter", []RedactionHit{{"private_key", 1}}},
		{"pem_multiple_and_no_newline", "-----BEGIN A\n-----END A\n-----BEGIN B\n-----END B", "[redacted]\n[redacted]", []RedactionHit{{"private_key", 2}}},
		{"bearer_minimum_and_charset", "Bearer abcdefg Bearer abcd+/=. Bearer abcd!efgh", "Bearer abcdefg Bearer [redacted] Bearer abcd!efgh", []RedactionHit{{"bearer", 1}}},
		{"rust_whitespace_not_go_whitespace", "Bearer\u001cabcdefgh Bearer\u200babcdefgh", "Bearer\u001cabcdefgh Bearer\u200babcdefgh", []RedactionHit{}},
		{"empty", "", "", []RedactionHit{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactText(tc.input)
			if got.Value != tc.want || !reflect.DeepEqual(got.Hits, tc.hits) {
				t.Fatalf("got %#v; want value %q hits %#v", got, tc.want, tc.hits)
			}
		})
	}
}

func TestJSONRedactsSensitiveKeysAndNestedStrings(t *testing.T) {
	input := map[string]any{"username": "alice", "password": "hunter2", "config": map[string]any{"api_key": "xyz", "note": "contact a.b@example.com"}, "items": []any{map[string]any{"Authorization": "Bearer t"}}}
	want := map[string]any{"username": "alice", "password": "[redacted]", "config": map[string]any{"api_key": "[redacted]", "note": "contact [redacted]"}, "items": []any{map[string]any{"Authorization": "[redacted]"}}}
	got := RedactJSON(input)
	if !reflect.DeepEqual(got.Value, want) || !reflect.DeepEqual(got.Hits, []RedactionHit{{"api_key", 1}, {"authorization", 1}, {"email", 1}, {"password", 1}}) {
		t.Fatalf("got %#v", got)
	}
	if input["password"] != "hunter2" || input["config"].(map[string]any)["note"] != "contact a.b@example.com" {
		t.Fatal("mutated input")
	}
}

func TestSensitiveKeyPrecedence(t *testing.T) {
	cases := []struct{ key, kind string }{
		{"PASSWORD_api_key", "password"}, {"passwd", "password"}, {"api_key_private_key", "api_key"}, {"APIKEY", "api_key"}, {"access_key", "api_key"}, {"accesskey", "api_key"},
		{"private_key_secret", "private_key"}, {"privatekey", "private_key"}, {"client_secret_authorization", "secret"}, {"secret", "secret"},
		{"authorization_credential", "authorization"}, {"credential_cookie", "credential"}, {"cookie_token", "cookie"},
		{"refresh_token", "token"}, {"access_token", "token"}, {"id_token", "token"}, {"session_token", "token"}, {"tokenizer", "token"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			got := RedactJSON(map[string]any{tc.key: map[string]any{"password": "nested", "mail": "x@y.com"}})
			if !reflect.DeepEqual(got.Value, map[string]any{tc.key: "[redacted]"}) || !reflect.DeepEqual(got.Hits, []RedactionHit{{tc.kind, 1}}) {
				t.Fatalf("got %#v", got)
			}
		})
	}
}

func TestJSONScalarsAndNull(t *testing.T) {
	number := json.Number("90071992547409931234567890")
	input := []any{nil, true, false, number, 17, 1.25, map[string]any{"api-key": nil, "PRİVATEKEY": "keep", "Password": nil, "token_count": 17}, "a@b.c a@b.c"}
	want := []any{nil, true, false, number, 17, 1.25, map[string]any{"api-key": nil, "PRİVATEKEY": "keep", "Password": "[redacted]", "token_count": "[redacted]"}, "[redacted] [redacted]"}
	got := RedactJSON(input)
	if !reflect.DeepEqual(got.Value, want) || !reflect.DeepEqual(got.Hits, []RedactionHit{{"email", 2}, {"password", 1}, {"token", 1}}) {
		t.Fatalf("got %#v", got)
	}
	nilResult := RedactJSON(nil)
	if nilResult.Value != nil || len(nilResult.Hits) != 0 {
		t.Fatalf("null: %#v", nilResult)
	}
	data, err := json.Marshal(nilResult)
	if err != nil || string(data) != `{"value":null,"hits":[]}` {
		t.Fatalf("wire result %s: %v", data, err)
	}
}

func TestRedactTextKeyValuePairs(t *testing.T) {
	cases := []struct {
		name, input, want string
		hits              []RedactionHit
	}{
		{
			name:  "redacts_kv_email_jwt_aws_and_bearer",
			input: "user=alice_public_332 email=alice@example.com jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.signature12345 aws=AKIAIOSFODNN7EXAMPLE auth=Bearer supersecrettoken12345",
			want:  "user=alice_public_332 email=[redacted] jwt=[redacted] aws=[redacted] auth=Bearer [redacted]",
			hits:  []RedactionHit{{"aws_key", 1}, {"bearer", 1}, {"email", 1}, {"jwt", 1}},
		},
		{
			name:  "preserves_quotes_and_punctuation_in_kv",
			input: `email="alice@example.com", (aws='AKIAIOSFODNN7EXAMPLE'); jwt="eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig==" auth="Bearer supersecrettoken12345"`,
			want:  `email="[redacted]", (aws='[redacted]'); jwt="[redacted]" auth="Bearer [redacted]"`,
			hits:  []RedactionHit{{"aws_key", 1}, {"bearer", 1}, {"email", 1}, {"jwt", 1}},
		},
		{
			name:  "lowercase_kv_bearer",
			input: "auth=bearer abcdef123456",
			want:  "auth=bearer [redacted]",
			hits:  []RedactionHit{{"bearer", 1}},
		},
		{
			name:  "ordinary_empty_idempotent_and_case_boundaries",
			input: "user=alice_public_332 empty= a=b email=[redacted] auth=BEARER abcdefgh auth=Bearer short",
			want:  "user=alice_public_332 empty= a=b email=[redacted] auth=BEARER abcdefgh auth=Bearer short",
			hits:  []RedactionHit{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactText(tc.input)
			if got.Value != tc.want || !reflect.DeepEqual(got.Hits, tc.hits) {
				t.Fatalf("got %#v; want value %q hits %#v", got, tc.want, tc.hits)
			}
		})
	}
}
