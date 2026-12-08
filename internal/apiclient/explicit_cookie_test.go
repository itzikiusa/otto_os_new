package apiclient

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"otto/internal/netguard"
)

type explicitCookieFixtureTransport func(*http.Request) (*http.Response, error)

func (f explicitCookieFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSavedCurlExplicitCookieTakesPrecedenceOverScopedJar(t *testing.T) {
	parsed, err := ParseCurl(`curl -b 'sid=explicit-fixture' https://saved.example.invalid/first`)
	if err != nil {
		t.Fatal(err)
	}
	saved := Request{ID: "saved-request", Method: parsed.Method, URL: parsed.URL, Headers: parsed.Headers,
		Query: parsed.Query, Auth: parsed.Auth, Body: parsed.Body, BodyMode: parsed.BodyMode}
	req, err := buildRequest(t.Context(), requestToExecute(saved), nil, saved.URL)
	if err != nil {
		t.Fatal(err)
	}
	jar, err := newInspectableCookieJar()
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(req.URL, []*http.Cookie{{Name: "sid", Value: "jar-before", Path: "/"}})
	var paths, outgoing []string
	redirects := 0
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			redirects++
			return netguard.SourceRedirectPolicy(req, via)
		},
		Transport: explicitCookieFixtureTransport(func(req *http.Request) (*http.Response, error) {
			paths = append(paths, req.URL.Path)
			outgoing = append(outgoing, req.Header.Get("Cookie"))
			response := &http.Response{StatusCode: http.StatusOK, Request: req, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}
			if req.URL.Path == "/first" {
				response.StatusCode = http.StatusFound
				response.Header.Set("Location", "/after-redirect")
				response.Header.Set("Set-Cookie", "sid=jar-after; Path=/")
			}
			return response, nil
		}),
	}
	send := func(req *http.Request) {
		t.Helper()
		resp, err := sendAPIRequest(client, req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unexpected fixture status %d", resp.StatusCode)
		}
	}
	send(req)
	saved.Headers = nil
	plain, err := buildRequest(t.Context(), requestToExecute(saved), nil, "https://saved.example.invalid/plain")
	if err != nil {
		t.Fatal(err)
	}
	send(plain)
	if got := strings.Join(paths, ","); got != "/first,/after-redirect,/plain" || redirects != 1 {
		t.Fatalf("saved request lost its redirect behavior: %s (%d redirects)", got, redirects)
	}
	if got := strings.Join(outgoing, ","); got != "sid=explicit-fixture,sid=explicit-fixture,sid=jar-after" {
		t.Fatalf("explicit cookie or scoped jar changed: %s", got)
	}
	if client.Jar != jar || req.Header.Get("Cookie") != "sid=explicit-fixture" {
		t.Fatal("request replaced the shared cookie jar or mutated the saved header")
	}
}
