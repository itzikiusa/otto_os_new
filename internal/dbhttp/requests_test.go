package dbhttp

import (
	"net/http/httptest"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestQueryRequestSourceDecodeRejectsDuplicatesTypesAndPreservesNumbers(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"statement":"GET key","Statement":"ignored","params":{"n":9007199254740993},"query_id":"id"}`, 200},
		{`{"statement":"GET key","statement":"SET key value"}`, 422},
		{`{"statement":"GET key","max_rows":-1}`, 422},
		{`{"statement":"GET key","explain":null}`, 422},
		{`{"statement":"GET key","mask":null}`, 200},
		{`["GET key"]`, 200},
		{`{"Statement":"GET key"}`, 422},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", "application/json")
		var query model.QueryRequest
		accepted := decodeRequest(response, request, queryRequestSchema, &query)
		if tc.status == 200 {
			if !accepted || query.Statement != "GET key" {
				t.Fatal(tc.body, response.Code, response.Body.String(), query)
			}
		} else if accepted || response.Code != tc.status {
			t.Fatal(tc.body, response.Code, response.Body.String())
		}
	}
}
func TestRequestExtractionSourceMediaAndBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		media, body string
		status      int
	}{{"text/plain", `{}`, 415}, {"application/json", strings.Repeat(" ", 2*1024*1024+1), 413}, {"application/json", `{"statement":`, 400}} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", tc.media)
		var query model.QueryRequest
		if decodeRequest(response, request, queryRequestSchema, &query) || response.Code != tc.status {
			t.Fatal(response.Code, response.Body.String())
		}
	}
}

func TestUnsignedRequestDiagnosticMatchesSourceTypeNames(t *testing.T) {
	for _, tc := range []struct{ field, want string }{{"max_rows", "invalid value: integer `-1`, expected usize"}, {"timeout_ms", "invalid value: integer `-1`, expected u64"}, {"offset", "invalid value: integer `-1`, expected u64"}} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/", strings.NewReader(`{"statement":"GET key","`+tc.field+`":-1}`))
		request.Header.Set("Content-Type", "application/json")
		var query model.QueryRequest
		if decodeRequest(response, request, queryRequestSchema, &query) || response.Code != 422 || !strings.Contains(response.Body.String(), tc.want) {
			t.Fatal(response.Code, response.Body.String())
		}
	}
}

func TestUnsignedRequestRejectsAtContainerToken(t *testing.T) {
	for _, tc := range []struct{ value, actual string }{{"[]", "sequence"}, {"{}", "map"}, {"[", "sequence"}, {`{"broken":`, "map"}} {
		prefix := `{"statement":"SELECT 1","max_rows":`
		response := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/", strings.NewReader(prefix+tc.value+"}"))
		request.Header.Set("Content-Type", "application/json")
		var query model.QueryRequest
		want := "max_rows: invalid type: " + tc.actual + ", expected usize at line 1 column 35"
		if decodeRequest(response, request, queryRequestSchema, &query) || response.Code != 422 || !strings.Contains(response.Body.String(), want) {
			t.Fatal(tc.value, response.Code, response.Body.String())
		}
	}
}
