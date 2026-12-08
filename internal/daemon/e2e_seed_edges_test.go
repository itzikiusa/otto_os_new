package daemon

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"otto/internal/review"
	"strings"
	"testing"
	"time"
)

func TestIntegratedE2ESeedSourceDTOCaseArraysUnknownAndLimits(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "1")
	p := "/api/v1/workspaces/" + ws + "/__e2e/review"
	for _, body := range []string{`{"Repo_id":"seed-repo"}`, `{"repo_id":"seed-repo","repo_id":"seed-repo"}`, `{"repo_id":"seed-repo","pr_number":-1}`, `{"repo_id":"seed-repo","agents":[{"name":"x"}]}`, `{"repo_id":"seed-repo","agents":{}}`, `{"repo_id":"seed-repo","prompts":[null]}`, `{"repo_id":"seed-repo","diff":1}`} {
		status(t, call(t, f.app.handler, "POST", p, body, token, nil), 422)
	}
	for _, body := range []string{`["seed-repo"]`, `["seed-repo",null,[],["prompt"],"diff","done"]`, `{"repo_id":"seed-repo","unknown":"\ud800"}`, `{"repo_id":"seed-repo","unknown":1e999}`} {
		status(t, call(t, f.app.handler, "POST", p, body, token, nil), 200)
	}
	deep := strings.Repeat("[", 10050) + `"\ud800"` + strings.Repeat("]", 10050)
	body := `{"repo_id":"seed-repo","agents":[{"name":"first","provider":"codex","model":"m","status":"running","note":"","comment_count":0,"unknown":` + deep + `,"findings":[{"severity":"bug","body":"body","unknown":` + deep + `}]}]}`
	w := call(t, f.app.handler, "POST", p, body, token, nil)
	status(t, w, 200)
	var r review.Review
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil || len(r.Agents) != 1 || len(r.Agents[0].Findings) != 1 {
		t.Fatal(e, w.Body.String())
	}
	fp := "/api/v1/workspaces/" + ws + "/__e2e/findings"
	for _, body := range []string{`{"review_id":"x","repo_id":"seed-repo","severity":null}`, `{"review_id":"x","repo_id":"seed-repo","title":null}`, `{"review_id":"x","repo_id":"seed-repo","line":9223372036854775808}`, `{"review_id":"x","repo_id":"seed-repo","requires_human_approval":"true"}`} {
		status(t, call(t, f.app.handler, "POST", fp, body, token, nil), 422)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/%FF/__e2e/review", `{}`, token, nil), 400)
}
func TestIntegratedE2ESeedReviewAgentStopSourceControls(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "1")
	agent := func(name, status string) string {
		return fmt.Sprintf(`{"name":%q,"provider":"codex","model":"","status":%q,"note":"","comment_count":0,"session_id":null,"findings":[]}`, name, status)
	}
	r := seedReviewCall(t, f, token, ws, `,"agents":[`+agent("Correctness", "running")+`,`+agent("Security", "running")+`,`+agent("Summarizer", "pending")+`]`)
	w := call(t, f.app.handler, "POST", "/api/v1/reviews/"+r.ID+"/agents/0/stop", "", token, nil)
	status(t, w, 202)
	var got review.Review
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.Agents[0].Status != "error" || got.Agents[0].Note != "stopped by user" || got.Agents[1].Status != "running" || got.Agents[2].Status != "pending" || got.Status != review.ReviewRunning {
		t.Fatal(got)
	}
	r = seedReviewCall(t, f, token, ws, `,"agents":[`+agent("Correctness", "done")+`,`+agent("Waiting", "waiting")+`,`+agent("Summarizer", "running")+`]`)
	p := "/api/v1/reviews/" + r.ID + "/agents/"
	for _, v := range []struct {
		index string
		code  int
	}{{"0", 409}, {"1", 202}, {"1", 409}, {"2", 409}, {"9", 400}} {
		status(t, call(t, f.app.handler, "POST", p+v.index+"/stop", "", token, nil), v.code)
	}
}
func TestIntegratedE2ESeedWriterIOJoinedAtClose(t *testing.T) {
	f, token, ws, _ := seedFixture(t, "1")
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/__e2e/review", strings.NewReader(`{"repo_id":"seed-repo"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	writer := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(writer, req) }()
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		t.Fatal("writer never entered")
	}
	closeDone := make(chan struct{})
	go func() { defer close(closeDone); f.app.Close() }()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("writer survived Close")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request survived Close")
	}
}
