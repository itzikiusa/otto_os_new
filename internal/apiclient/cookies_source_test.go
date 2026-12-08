package apiclient

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestCookieListingSourceAttrsExpiredAndRejectedDomain(t *testing.T) {
	j, _ := newInspectableCookieJar()
	u, _ := url.Parse("https://sub.example.test/dir/page")
	j.SetCookies(u, []*http.Cookie{{Name: "host", Value: "a"}, {Name: "domain", Value: "b", Domain: ".example.test", Path: "/"}, {Name: "bad", Value: "x", Domain: "elsewhere.test"}})
	got := j.snapshot()
	if len(got) != 2 {
		t.Fatal(got)
	}
	by := map[string]CookieView{}
	for _, c := range got {
		by[c.Name] = c
	}
	if by["host"].Domain != "" || by["host"].Path != "/" || by["domain"].Domain != "example.test" {
		t.Fatal(got)
	}
	j.SetCookies(u, []*http.Cookie{{Name: "host", Value: "deleted", MaxAge: -1}})
	got = j.snapshot()
	if len(got) != 2 || len(j.Cookies(u)) != 1 {
		t.Fatal("source iter_any retains expired generation", got, j.Cookies(u))
	}
	for _, c := range got {
		if c.Name == "host" && c.Value != "a" {
			t.Fatal(c)
		}
	}
	j.clear()
	if len(j.snapshot()) != 0 || len(j.Cookies(u)) != 0 {
		t.Fatal("clear must mutate shared jar")
	}
}
func TestCookieListingClearSharesHeldClientsAndCallerScopes(t *testing.T) {
	e := newTestExecutor(t, testRepo(t), &memorySecrets{values: map[string]string{}})
	u, _ := url.Parse("https://example.test/")
	c, release, err := e.client("w1", "alice", false, ExecuteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "private"}})
	rows, err := e.ListCookies(context.Background(), "w1", "alice")
	if err != nil || len(rows) != 1 || rows[0].Value != "private" {
		t.Fatal(rows, err)
	}
	for _, s := range [][2]string{{"w2", "alice"}, {"w1", "bob"}} {
		rows, err = e.ListCookies(context.Background(), s[0], s[1])
		if err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
	if err = e.ClearCookies(context.Background(), "w1", "alice"); err != nil {
		t.Fatal(err)
	}
	if len(c.Jar.Cookies(u)) != 0 {
		t.Fatal("cached client retained pre-clear credentials")
	}
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "next", Value: "new"}})
	rows, err = e.ListCookies(context.Background(), "w1", "alice")
	if err != nil || len(rows) != 1 || rows[0].Name != "next" {
		t.Fatal(rows, err)
	}
	e.mu.Lock()
	jar := e.jars["w1\x1falice"]
	jar.used = time.Now().Add(-13 * time.Hour)
	e.jars["w1\x1falice"] = jar
	e.mu.Unlock()
	rows, err = e.ListCookies(context.Background(), "w1", "alice")
	if err != nil || len(rows) != 1 {
		t.Fatal("client hold prevents idle eviction", rows, err)
	}
	release()
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ListCookies(context.Background(), "w1", "alice"); err == nil {
		t.Fatal("retired executor admitted cookie listing")
	}
}

func TestCookieSourceIDNAAndEncodedDefaultPath(t *testing.T) {
	j, _ := newInspectableCookieJar()
	u, _ := url.Parse("https://bücher.test/foo%2Fbar/page")
	j.SetCookies(u, []*http.Cookie{{Name: "idn", Value: "yes", Domain: "bücher.test"}})
	v, _ := url.Parse("https://xn--bcher-kva.test/foo%2Fbar/next")
	if got := j.Cookies(v); len(got) != 1 || got[0].Value != "yes" {
		t.Fatal(got)
	}
	w, _ := url.Parse("https://xn--bcher-kva.test/foo/bar/next")
	if got := j.Cookies(w); len(got) != 0 {
		t.Fatal("encoded delimiter became a path separator", got)
	}
	if rows := j.snapshot(); len(rows) != 1 || rows[0].Domain != "bücher.test" || rows[0].Path != "/" {
		t.Fatal(rows)
	}
}

// Independent review vectors exercise actual response parsing. Source
// cookie-0.18.2 retains quotes and Some("") path; reqwest_cookie_store-0.10.0
// concatenates raw values for request cookies. Go's Quoted bit preserves that
// request wire spelling, even though its parsed Value omits the quote bytes.
func TestCookieSourceRawResponseAttributesAndQuotedRequestWire(t *testing.T) {
	u, _ := url.Parse("https://example.test/a/b")
	for _, tc := range []struct{ header, path, value, wire string }{
		{"empty=plain; Path=", "", "plain", "empty=plain"},
		{`quoted="quoted"; Path=/`, "/", `"quoted"`, `quoted="quoted"`},
		{`quoted=""; Path=/`, "/", `""`, `quoted=""`},
		{`absent=plain`, "/", "plain", "absent=plain"},
		{`path=plain; Path=/before; pAtH=  `, "", "plain", "path=plain"},
	} {
		t.Run(tc.header, func(t *testing.T) {
			j, e := newInspectableCookieJar()
			if e != nil {
				t.Fatal(e)
			}
			response := http.Response{Header: http.Header{"Set-Cookie": []string{tc.header}}}
			parsed := response.Cookies()
			if len(parsed) != 1 {
				t.Fatal(parsed)
			}
			j.SetCookies(u, parsed)
			rows := j.snapshot()
			if len(rows) != 1 || rows[0].Path != tc.path || rows[0].Value != tc.value {
				t.Fatalf("raw source path=%q value=%q got=%#v", tc.path, tc.value, rows)
			}
			request, _ := http.NewRequest(http.MethodGet, u.String(), nil)
			for _, c := range j.Cookies(u) {
				request.AddCookie(c)
			}
			if wire := request.Header.Get("Cookie"); wire != tc.wire {
				t.Fatalf("source wire=%q got=%q", tc.wire, wire)
			}
			if tc.path == "" {
				other, _ := url.Parse("https://example.test/outside")
				if len(j.Cookies(other)) != 0 {
					t.Fatal("empty raw path lost effective default /a scope")
				}
			}
		})
	}
	view := sourceCookieView(&http.Cookie{Name: "manual", Value: "quoted", Quoted: true})
	if view.Value != `"quoted"` || view.Path != "/" {
		t.Fatal(view)
	}
}

func TestCookieClearLeavesOtherUsersAndWorkspacesUntouched(t *testing.T) {
	e := newTestExecutor(t, testRepo(t), &memorySecrets{values: map[string]string{}})
	u, _ := url.Parse("https://example.test/")
	cAliceW1, relAliceW1, err := e.client("w1", "alice", false, ExecuteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer relAliceW1()
	cBobW1, relBobW1, err := e.client("w1", "bob", false, ExecuteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer relBobW1()
	cAliceW2, relAliceW2, err := e.client("w2", "alice", false, ExecuteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer relAliceW2()

	cAliceW1.Jar.SetCookies(u, []*http.Cookie{{Name: "sid", Value: "alice-w1"}})
	cBobW1.Jar.SetCookies(u, []*http.Cookie{{Name: "sid", Value: "bob-w1"}})
	cAliceW2.Jar.SetCookies(u, []*http.Cookie{{Name: "sid", Value: "alice-w2"}})

	if err = e.ClearCookies(context.Background(), "w1", "alice"); err != nil {
		t.Fatal(err)
	}
	if rows, err := e.ListCookies(context.Background(), "w1", "alice"); err != nil || len(rows) != 0 || len(cAliceW1.Jar.Cookies(u)) != 0 {
		t.Fatalf("alice/w1 cookies not cleared: rows=%v jar=%v err=%v", rows, cAliceW1.Jar.Cookies(u), err)
	}
	if rows, err := e.ListCookies(context.Background(), "w1", "bob"); err != nil || len(rows) != 1 || rows[0].Value != "bob-w1" || len(cBobW1.Jar.Cookies(u)) != 1 || cBobW1.Jar.Cookies(u)[0].Value != "bob-w1" {
		t.Fatalf("clearing alice/w1 affected bob/w1: rows=%v jar=%v err=%v", rows, cBobW1.Jar.Cookies(u), err)
	}
	if rows, err := e.ListCookies(context.Background(), "w2", "alice"); err != nil || len(rows) != 1 || rows[0].Value != "alice-w2" || len(cAliceW2.Jar.Cookies(u)) != 1 || cAliceW2.Jar.Cookies(u)[0].Value != "alice-w2" {
		t.Fatalf("clearing alice/w1 affected alice/w2: rows=%v jar=%v err=%v", rows, cAliceW2.Jar.Cookies(u), err)
	}
}
