package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

// Source api_automation_runs.rs::bounds_dataset_work_and_rejects_empty_automation.
func TestAutomationSourceBoundsDatasetWorkAndRejectsEmpty(t *testing.T) {
	if err := validateAutomation(StartApiAutomationRunReq{}, 0); err == nil {
		t.Fatal("empty accepted")
	}
	options := StartApiAutomationRunReq{Dataset: make([]map[string]any, 11)}
	if err := validateAutomation(options, 100); err == nil {
		t.Fatal("1100 accepted")
	}
	if err := validateAutomation(options, 90); err != nil {
		t.Fatal(err)
	}
}

func TestAutomationActualDatasetResetPinnedRequestsDurabilityAndProgress(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		paths = append(paths, q.URL.Path)
		mu.Unlock()
		if q.URL.Path == "/row1" {
			once.Do(func() { close(entered); <-release })
		}
		_, _ = io.WriteString(w, `{"next":"chained"}`)
	}))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Pinned", Method: "GET", URL: server.URL + "/{{row}}"})
	if err != nil {
		t.Fatal(err)
	}
	automation, err := r.SaveAutomation(ctx, "w1", "", UpsertAutomation{Name: "Rows", Steps: []any{map[string]any{"request_id": saved.ID, "extract": []any{map[string]any{"var": "row", "path": "$.next"}}}, map[string]any{"request_id": saved.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	engine, err := NewAutomationEngine(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	initial, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{Dataset: []map[string]any{{"row": "row1"}, {"row": "row2"}}})
	if err != nil || initial.Status != "running" || len(initial.Report.Steps) != 0 || initial.DatasetRows != 2 {
		t.Fatal(initial, err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first send missing")
	}
	// Editing after Start must not retarget already-pinned remaining requests.
	if _, err = r.SaveRequest(ctx, "w1", saved.ID, UpsertRequest{Name: "Edited", Method: "GET", URL: server.URL + "/edited"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := engine.Wait(wait, "w1", initial.ID)
	if err != nil || result.Status != "passed" || !result.Report.Passed || len(result.Report.Steps) != 4 {
		t.Fatal(result, err)
	}
	mu.Lock()
	gotPaths := append([]string{}, paths...)
	mu.Unlock()
	if !reflect.DeepEqual(gotPaths, []string{"/row1", "/chained", "/row2", "/chained"}) {
		t.Fatal(gotPaths)
	}
	if !reflect.DeepEqual(result.ResultRows, []uint64{0, 0, 1, 1}) || len(result.ResultIDs) != 4 {
		t.Fatal(result)
	}
	deltaAt := uint64(2)
	delta, err := r.GetRun(ctx, "w1", initial.ID, &deltaAt)
	if err != nil || delta.Snapshot != nil || len(delta.Report.Steps) != 2 || delta.ResultIDs[0] != result.ResultIDs[2] {
		t.Fatal(delta, err)
	}
	history, err := r.ListHistory(ctx, "w1", HistoryQuery{})
	if err != nil || len(history) != 4 {
		t.Fatal(history, err)
	}
	for _, entry := range history {
		snapshot := entry.Request.(map[string]any)
		if snapshot["source"] != "automation_run" || snapshot["automation_run_id"] != initial.ID || snapshot["step_result_id"] == nil {
			t.Fatal(snapshot)
		}
	}
}

func TestAutomationCancelRetainsCompletedRowsAndCloseJoinsInflight(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	entered := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { entered <- struct{}{}; <-q.Context().Done() }))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Wait", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	automation, err := r.SaveAutomation(ctx, "w1", "", UpsertAutomation{Name: "Wait", Steps: []any{map[string]any{"request_id": saved.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	engine, err := NewAutomationEngine(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request absent")
	}
	before, err := engine.Cancel(ctx, "w1", initial.ID)
	if err != nil || before.Status != "running" {
		t.Fatal(before, err)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := engine.Wait(wait, "w1", initial.ID)
	if err != nil || result.Status != "cancelled" || result.Error == nil || *result.Error != "Run cancelled. An in-flight request may already have reached its server." || len(result.Report.Steps) != 0 {
		t.Fatal(result, err)
	}
	second, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("second request absent")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	result, err = r.GetRun(ctx, "w1", second.ID, nil)
	if err != nil || result.Status != "interrupted" || len(result.Report.Steps) != 0 {
		t.Fatal(result, err)
	}
	if _, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{}); err == nil {
		t.Fatal("closed engine admitted")
	}
}

func TestAutomationDurableAppendFailureNeverStartsNextSend(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var mu sync.Mutex
	sends := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		sends++
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Send", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	automation, err := r.SaveAutomation(ctx, "w1", "", UpsertAutomation{Name: "Two", Steps: []any{map[string]any{"request_id": saved.ID}, map[string]any{"request_id": saved.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.Writer.Exec("CREATE TRIGGER private_fail_step BEFORE INSERT ON api_automation_run_steps BEGIN SELECT RAISE(ABORT,'synthetic durable write failure'); END"); err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	engine, err := NewAutomationEngine(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	initial, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{})
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := engine.Wait(wait, "w1", initial.ID)
	if err != nil || result.Status != "interrupted" || result.Error == nil || len(result.Report.Steps) != 0 || result.Report.Passed {
		t.Fatal(result, err)
	}
	mu.Lock()
	count := sends
	mu.Unlock()
	if count != 1 {
		t.Fatal("uncertain send replayed or next step started", count)
	}
	history, err := r.ListHistory(ctx, "w1", HistoryQuery{})
	if err != nil || len(history) != 1 {
		t.Fatal(history, err)
	}
}

func TestAutomationStopOnFailureAndOptInRetention(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Send", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	automation, err := r.SaveAutomation(ctx, "w1", "", UpsertAutomation{Name: "Stop", Steps: []any{map[string]any{"request_id": saved.ID, "assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 201}}}, map[string]any{"request_id": saved.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	engine, err := NewAutomationEngine(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	for i := 0; i < 2; i++ {
		initial, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{StopOnFailure: true})
		if err != nil {
			t.Fatal(err)
		}
		wait, cancel := context.WithTimeout(ctx, 3*time.Second)
		result, err := engine.Wait(wait, "w1", initial.ID)
		cancel()
		if err != nil || result.Status != "failed" || len(result.Report.Steps) != 1 || result.Report.Passed {
			t.Fatal(result, err)
		}
	}
	runs, err := r.ListRuns(ctx, "w1", &automation.ID, nil)
	if err != nil || len(runs) != 2 {
		t.Fatal("default must retain every report", runs, err)
	}
	if _, err := r.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true,"automation_runs_keep":1,"history_max_rows":1}}' WHERE id='w1'`); err != nil {
		t.Fatal(err)
	}
	initial, err := engine.Start(ctx, "w1", automation.ID, Actor{UserID: "alice"}, StartApiAutomationRunReq{StopOnFailure: true})
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err = engine.Wait(wait, "w1", initial.ID); err != nil {
		t.Fatal(err)
	}
	runs, err = r.ListRuns(ctx, "w1", &automation.ID, nil)
	if err != nil || len(runs) != 1 || runs[0].ID != initial.ID {
		t.Fatal(runs, err)
	}
	history, err := r.ListHistory(ctx, "w1", HistoryQuery{})
	if err != nil || len(history) != 1 {
		t.Fatal(history, err)
	}
}
