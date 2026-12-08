package dbhttp

import "testing"

func TestAssistCorrelationHTTPOptionalExtraction(t *testing.T) {
	adapter, _, call := handlerFixture(t)
	var id string
	ok(t, adapter.(*handler).o.Store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&id))
	for _, body := range []string{`{"question":"x"}`, `{"question":"x","client_request_id":null}`, `{"question":"x","client_request_id":""}`, `{"question":"x","client_request_id":"turn-1"}`} {
		response := call("alice", "POST", "/connections/"+id+"/db/assist", body)
		if response.Code != 400 {
			t.Fatal(body, response.Code, response.Body.String())
		}
	}
	for _, body := range []string{`{"question":"x","client_request_id":1}`, `{"question":"x","client_request_id":true}`, `{"question":"x","client_request_id":{}}`} {
		response := call("alice", "POST", "/connections/"+id+"/db/assist", body)
		if response.Code != 422 {
			t.Fatal(body, response.Code, response.Body.String())
		}
	}
}
