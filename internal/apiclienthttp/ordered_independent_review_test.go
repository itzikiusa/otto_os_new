package apiclienthttp

import (
	"context"
	"otto/internal/apiclient"
	"strings"
	"testing"
)

func TestReviewOrderedHTTPSecretSplitAndOmittedAuthKeepCurrentSafeValue(t *testing.T) {
	h := setupHTTP(t).(*handler)
	base := "/api/v1/workspaces/w1/api-client/requests"
	headers := `[{"value":"v","key":"X","nested":{"z":1000000000000000.1,"a":2}}]`
	q := `[{"value":"x","key":"q"}]`
	w := call(h, "POST", base, "root", `{"name":"n","method":"GET","url":"https://not-contacted.invalid","headers":`+headers+`,"query":`+q+`,"auth":{"z":1,"type":"bearer","token":"synthetic-review-only","a":2}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := bodyObject(t, w)["id"].(string)
	wantAuth := `{"z":1,"type":"bearer","token":{"$secret":"` + apiclient.RequestSecretRef(id) + `"},"a":2}`
	read := func() (string, string, string) {
		var a, b, c string
		if e := h.o.Store.Reader.QueryRowContext(context.Background(), `SELECT headers_json,query_json,auth_json FROM api_requests WHERE id=?`, id).Scan(&a, &b, &c); e != nil {
			t.Fatal(e)
		}
		return a, b, c
	}
	a, b, c := read()
	if a != `[{"value":"v","key":"X","nested":{"z":1000000000000000.0,"a":2}}]` || b != q || c != wantAuth {
		t.Fatal(a, b, c)
	}
	for _, result := range []string{w.Body.String(), c} {
		if strings.Contains(result, "synthetic-review-only") {
			t.Fatal("plaintext auth escaped split", result)
		}
	}
	w = call(h, "PATCH", base+"/"+id, "root", `{"name":"changed","method":"GET","url":"https://not-contacted.invalid"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, _, c = read()
	if c != wantAuth {
		t.Fatal("omitted auth lost source retained marker order", c)
	}
	w = call(h, "GET", base+"/"+id, "root", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"auth":`+wantAuth) || strings.Contains(w.Body.String(), "synthetic-review-only") {
		t.Fatal(w.Code, w.Body.String())
	}
}
