package meta

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type walkthroughRoundTrip func(*http.Request) (*http.Response, error)

func (f walkthroughRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestSourceWalkthroughSafeRebuildAndOneHop(t *testing.T) {
	for _, raw := range []string{"https://github.com/owner/repo/releases/download/walkthroughs/a.mp4?x=1#fragment", "https://name:secret@github.com:443/owner/a?sig=x"} {
		calls := 0
		c := &http.Client{Transport: walkthroughRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "HEAD" || r.URL.User != nil || r.URL.Fragment != "" || r.URL.Host != "github.com" || r.Header.Get("User-Agent") != "otto-walkthroughs" {
				t.Fatalf("unsafe request: %s", r.URL)
			}
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://release-assets.githubusercontent.com/signed?token=private"}}, Body: io.NopCloser(strings.NewReader("ignored"))}, nil
		})}
		url, e := resolveWalkthroughUsing(context.Background(), raw, c, func(context.Context, string) error { return nil })
		if e != nil || url != "https://release-assets.githubusercontent.com/signed?token=private" || calls != 1 {
			t.Fatal(url, e, calls)
		}
	}
}
func TestSourceWalkthroughRejectsOriginBeforeDial(t *testing.T) {
	for _, raw := range []string{"http://github.com/a", "https://github.com:444/a", "https://example.com/a", "https://github.com.evil/a", "not a URL"} {
		called := false
		_, e := resolveWalkthroughUsing(context.Background(), raw, nil, func(context.Context, string) error { called = true; return nil })
		if e == nil || called {
			t.Fatal(raw, e, called)
		}
	}
}
func TestSourceWalkthroughStatusesAndGuard(t *testing.T) {
	for _, tc := range []struct {
		code     int
		location string
		want     string
	}{{200, "", "https://github.com/a"}, {301, "", "redirect without Location"}, {302, "http://unsafe/a", "redirect target is not https"}, {404, "", "https://github.com/a: HTTP 404 Not Found"}, {599, "", "https://github.com/a: HTTP 599 <unknown status code>"}, {307, "", "redirect target is not https"}} {
		c := &http.Client{Transport: walkthroughRoundTrip(func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			if tc.location != "" || tc.code == 307 {
				h.Set("Location", tc.location)
			}
			return &http.Response{StatusCode: tc.code, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		})}
		url, e := resolveWalkthroughUsing(context.Background(), "https://github.com/a", c, func(context.Context, string) error { return nil })
		if tc.code == 200 {
			if e != nil || url != tc.want {
				t.Fatal(url, e)
			}
		} else if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(e)
		}
	}
	denied := errors.New("private guard refusal")
	_, e := resolveWalkthroughUsing(context.Background(), "https://github.com/a", nil, func(context.Context, string) error { return denied })
	if e == nil || !strings.Contains(e.Error(), denied.Error()) {
		t.Fatal(e)
	}
}
