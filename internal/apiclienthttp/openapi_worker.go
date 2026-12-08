package apiclienthttp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"

	"otto/internal/apiclient"
)

const openAPIWorkerProtocolVersion = 1

type openAPIWorkerRequest struct {
	Version int               `json:"version"`
	Input   openAPIWorkerData `json:"input"`
}

type openAPIWorkerData struct {
	Collection struct {
		Name string `json:"name"`
	} `json:"collection"`
	Requests []openAPIWorkerSavedReq `json:"requests"`
}

// Deliberately omits Auth and scripts so no credential or secret marker ever
// crosses the plugin worker boundary.
type openAPIWorkerSavedReq struct {
	Name     string `json:"name"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	Headers  any    `json:"headers"`
	Query    any    `json:"query"`
	BodyMode string `json:"body_mode"`
	Body     string `json:"body"`
	Extras   any    `json:"extras"`
}

type openAPIWorkerResponse struct {
	Version int            `json:"version"`
	Output  map[string]any `json:"output"`
	Error   string         `json:"error"`
}

// NewProtocolOpenAPIExporter builds a stateless OpenAPIExporter backed by an
// injected protocolVersion=1 newline-delimited JSON transport (e.g. an installed
// otto-plugin-api worker session). Returning an error or nil causes http.go to
// fall back transparently to native apiclient.CollectionToOpenAPI.
func NewProtocolOpenAPIExporter(exchange func(context.Context, []byte) ([]byte, error)) func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error) {
	return func(ctx context.Context, col apiclient.Collection, reqs []apiclient.Request) (map[string]any, error) {
		if exchange == nil {
			return nil, errors.New("openapi worker exchange not configured")
		}
		var payload openAPIWorkerRequest
		payload.Version = openAPIWorkerProtocolVersion
		payload.Input.Collection.Name = col.Name
		payload.Input.Requests = make([]openAPIWorkerSavedReq, 0, len(reqs))
		for i := range reqs {
			r := reqs[i]
			payload.Input.Requests = append(payload.Input.Requests, openAPIWorkerSavedReq{
				Name:     r.Name,
				Method:   r.Method,
				URL:      r.URL,
				Headers:  redactOpenAPIWorkerHeaders(r.Headers),
				Query:    r.Query,
				BodyMode: r.BodyMode,
				Body:     r.Body,
				Extras:   redactOpenAPIWorkerExtras(r.Extras),
			})
		}
		frame, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return nil, err
		}
		var reply openAPIWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return nil, err
		}
		if reply.Version != openAPIWorkerProtocolVersion || reply.Error != "" || reply.Output == nil {
			return nil, errors.New("openapi worker declined export")
		}
		return reply.Output, nil
	}
}

// ExchangeLineOverReadWriter exchanges a single newline-delimited JSON frame
// over a persistent same-PID worker pipe.
func ExchangeLineOverReadWriter(rw io.ReadWriter, frame []byte) ([]byte, error) {
	if _, err := rw.Write(frame); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(rw).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return line, nil
}

// redactOpenAPIWorkerHeaders strips credential headers matching Otto's shared
// apiclient.IsSensitiveHeader policy before crossing the plugin worker boundary
// so sensitive values never reach the worker and output stays byte-identical to
// native apiclient.CollectionToOpenAPI.
func redactOpenAPIWorkerHeaders(raw any) any {
	rows, ok := raw.([]any)
	if !ok {
		return raw
	}
	out := make([]any, 0, len(rows))
	for i := range rows {
		m, ok := rows[i].(map[string]any)
		if !ok {
			out = append(out, rows[i])
			continue
		}
		if key, ok := m["key"].(string); ok && apiclient.IsSensitiveHeader(key) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// redactOpenAPIWorkerExtras keeps only the three safe OpenAPI metadata keys
// exported by CollectionToOpenAPI, preventing pre/post scripts or custom secret
// fields from ever crossing the worker pipe.
func redactOpenAPIWorkerExtras(raw any) any {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	safe := map[string]any{}
	for _, k := range []string{"docs_md", "settings", "graphql_variables"} {
		if v, exists := m[k]; exists {
			safe[k] = v
		}
	}
	if len(safe) == 0 {
		return nil
	}
	return safe
}
