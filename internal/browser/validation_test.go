package browser

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/sqlast"
	"strings"
	"testing"
)

func TestSourceHostURLTitleValidation(t *testing.T) {
	for _, url := range []string{"https://example.com/", "http://127.0.0.1:3000/x", "about:blank"} {
		if e := ValidateTabURL(url); e != nil {
			t.Fatal(url, e)
		}
	}
	for _, url := range []string{"", "javascript:alert(1)", "file:///etc/passwd", "about:srcdoc", strings.Repeat("x", 8193)} {
		if e := ValidateTabURL(url); e == nil {
			t.Fatal(url)
		}
	}
	if got := CleanTitle("  Hello\n\tworld "); got != "Hello world" {
		t.Fatal(got)
	}
	if got := CleanTitle(strings.Repeat("界", 301)); len([]rune(got)) != 300 {
		t.Fatal(len([]rune(got)))
	}
	p := new(queryParser)
	if e := CheckQuerySelector(context.Background(), p, strings.Repeat("界", 513)); e == nil {
		t.Fatal("source selector cap ignored")
	}
	_ = sqlast.HTMLExtract{}
}

func TestSourceHostURLParseErrorProjectionAndPermissivePercent(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"not a url", "relative URL without a base"},
		{"https://", "empty host"},
		{"https://example.com:bad", "invalid port number"},
		{"https://[bad", "invalid IPv6 address"},
		{"https://999.1.1.1", "invalid IPv4 address"},
	} {
		err := ValidateTabURL(tc.url)
		var typed core.Error
		if !errors.As(err, &typed) || typed.Kind != core.Invalid || typed.Detail != "invalid url: "+tc.want {
			t.Fatal(tc.url, err)
		}
	}
	if err := ValidateTabURL("https://example.com/%not-an-escape"); err != nil {
		t.Fatal("source URL accepts malformed percent path", err)
	}
}
