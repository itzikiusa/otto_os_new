package openapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestExportOpenAPIPreservesSavedRequestFields(t *testing.T) {
	input := json.RawMessage(`{
		"collection":{"name":"Orders"},
		"requests":[
			{"name":"Create order","method":"POST","url":"https://{{host}}/v1/{{tenant}}/orders?a=1#ignore",
			 "headers":[{"key":"Accept","value":"application/json"},{"key":"Authorization","value":"private-auth"},{"key":"X-Trace","value":"trace"},{"key":"X-Off","value":"off","enabled":false},null],
			 "query":[{"key":"filter","value":"new"},{"key":"missing","enabled":true},{"key":"","value":"ignored"}],
			 "body_mode":"json","body":"{\"units\":2}",
			 "extras":{"docs_md":"Creates a new order","settings":{"timeout_ms":2000},"graphql_variables":"{\"locale\":\"en\"}","pre_request_script":"private-script"},
			 "auth":{"type":"bearer","token":"private-token"}},
			{"name":"Skip stream","method":"WS","url":"wss://example.test/socket"},
			{"name":"List orders","method":"GET","url":"https://example.test/v1/{{tenant}}/orders","body_mode":"none","body":"old body"}
		]
	}`)
	want := `{"openapi":"3.0.3","info":{"title":"Orders","version":"1.0.0"},"paths":{"/v1/{{tenant}}/orders":{
		"get":{"operationId":"get_v1___tenant___orders","summary":"List orders","responses":{"default":{"description":"Default response"}}},
		"post":{"operationId":"post_v1___tenant___orders","summary":"Create order","description":"Creates a new order",
			"x-otto-settings":{"timeout_ms":2000},"x-otto-graphql-variables":"{\"locale\":\"en\"}",
			"parameters":[{"name":"filter","in":"query","required":false,"schema":{"type":"string"},"example":"new"},
				{"name":"missing","in":"query","required":false,"schema":{"type":"string"},"example":""},
				{"name":"X-Trace","in":"header","required":false,"schema":{"type":"string"},"example":"trace"}],
			"requestBody":{"content":{"application/json":{"example":{"units":2}}}},
			"responses":{"default":{"description":"Default response"}}}
	}}}`
	got := export(t, input)
	if strings.Contains(got, "private-") {
		t.Fatal("export includes request credentials or script source")
	}
	assertJSON(t, got, want)
}

func TestExportMatchesPathMergingAndBodyExamples(t *testing.T) {
	got := export(t, json.RawMessage(`{"collection":{"name":"Forms"},"requests":[
		{"name":"old","method":"patch","url":"http://127.0.0.1"},
		{"name":"later","method":"PATCH","url":"https://localhost/#old","body_mode":"graphql","body":"{broken"},
		{"name":"quoted","method":"PUT","url":"relative","body_mode":"form","body":"x=a"}
	]}`))
	assertJSON(t, got, `{"openapi":"3.0.3","info":{"title":"Forms","version":"1.0.0"},"paths":{
		"/":{"patch":{"operationId":"patch_","summary":"later","requestBody":{"content":{"application/json":{"example":"{broken"}}},"responses":{"default":{"description":"Default response"}}}},
		"/relative":{"put":{"operationId":"put_relative","summary":"quoted","requestBody":{"content":{"application/x-www-form-urlencoded":{"example":"x=a"}}},"responses":{"default":{"description":"Default response"}}}}
	}}`)
}

func TestExportLeavesUnsupportedJSONExamplesAsText(t *testing.T) {
	for _, body := range []string{"1e500", strings.Repeat("[", 128) + "0" + strings.Repeat("]", 128)} {
		mediaType, example := bodyExample("json", body)
		if mediaType != "application/json" || example != body {
			t.Fatalf("unsupported structured example: %q, %T", mediaType, example)
		}
	}
}

func export(t *testing.T, input json.RawMessage) string {
	t.Helper()
	var request Input
	if err := json.Unmarshal(input, &request); err != nil {
		t.Fatal(err)
	}
	output, err := request.Export()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertJSON(t *testing.T, actual, expected string) {
	t.Helper()
	var got, want any
	if err := json.Unmarshal([]byte(actual), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %s\nwant %s", actual, expected)
	}
}
