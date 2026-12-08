package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestErrorParity(t *testing.T) {
	tests := []struct {
		kind    Kind
		status  int
		code    string
		message string
	}{
		{NotFound, 404, "not_found", "not found: example"},
		{Unauthorized, 401, "unauthorized", "unauthorized"},
		{Forbidden, 403, "forbidden", "forbidden: example"},
		{Conflict, 409, "conflict", "conflict: example"},
		{Invalid, 400, "invalid", "invalid: example"},
		{PayloadTooLarge, 413, "payload_too_large", "payload too large: example"},
		{UnsupportedMedia, 415, "unsupported_media_type", "unsupported media type: example"},
		{Upstream, 502, "upstream", "upstream: example"},
		{Internal, 500, "internal", "internal: example"},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			err := Error{Kind: tt.kind, Detail: "example"}
			if err.Error() != tt.message || err.Status() != tt.status || err.Code() != tt.code {
				t.Fatalf("got (%q, %d, %q), want (%q, %d, %q)", err.Error(), err.Status(), err.Code(), tt.message, tt.status, tt.code)
			}
			for name, input := range map[string]error{
				"value":   err,
				"pointer": &err,
			} {
				t.Run(name, func(t *testing.T) {
					// Handlers receive the error interface; wrapping it must retain
					// whichever concrete representation the caller returned.
					for label, candidate := range map[string]error{
						"direct":  input,
						"wrapped": fmt.Errorf("handler: %w", input),
					} {
						t.Run(label, func(t *testing.T) {
							status, problem := AsProblem(candidate)
							if status != tt.status || problem != (Problem{Code: tt.code, Message: tt.message}) {
								t.Fatalf("AsProblem = (%d, %+v), want (%d, %s, %q)", status, problem, tt.status, tt.code, tt.message)
							}
						})
					}
				})
			}
		})
	}
}

func TestAsProblemUnexpectedFailure(t *testing.T) {
	status, problem := AsProblem(errors.New("disk unavailable"))
	if status != 500 || problem != (Problem{Code: "internal", Message: "internal: disk unavailable"}) {
		t.Fatalf("unexpected failure = (%d, %+v)", status, problem)
	}
}

func TestProblemJSONShape(t *testing.T) {
	_, problem := AsProblem(Error{Kind: Invalid, Detail: "json: unexpected end of input"})
	data, err := json.Marshal(problem)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["code"] != "invalid" || fields["message"] != "invalid: json: unexpected end of input" {
		t.Fatalf("unexpected JSON body: %s", data)
	}
}

func TestErrorEmptyDetailPreservesPrefix(t *testing.T) {
	err := Error{Kind: Invalid}
	if err.Error() != "invalid: " {
		t.Fatalf("empty detail changed source prefix: %q", err.Error())
	}
}
