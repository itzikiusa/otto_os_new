// Package jenkins projects Jenkins read documents into Otto's public DTOs.
package jenkins

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

var errDocument = errors.New("unexpected Jenkins JSON document")

type Input struct {
	Operation   string  `json:"operation"`
	Body        string  `json:"body"`
	AgentsBody  string  `json:"agents_body"`
	Parent      string  `json:"parent"`
	Limit       uint64  `json:"limit"`
	Offset      uint64  `json:"offset"`
	QueueOffset uint64  `json:"queue_offset"`
	QueueLimit  *uint64 `json:"queue_limit"`
	AgentOffset uint64  `json:"agent_offset"`
	AgentLimit  *uint64 `json:"agent_limit"`
}

func Project(input Input) (any, error) {
	switch input.Operation {
	case "job_tree_page":
		return projectJobPage(input)
	case "list_builds":
		return projectBuilds(input.Body)
	case "queue_item":
		doc, err := decodeValue(input.Body)
		if err != nil {
			return nil, err
		}
		row := object(doc)
		return queueState{
			queueEntry:  queueItem(row),
			Cancelled:   boolean(row["cancelled"]),
			BuildNumber: optionalUint(object(row["executable"])["number"]),
		}, nil
	case "status", "status_summary":
		return projectStatus(input)
	case "stage_graph", "stage_view":
		return projectStages(input.Body, input.Operation == "stage_graph")
	default:
		return nil, errDocument
	}
}

func decodeValue(body string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errDocument
	}
	return value, nil
}

// Read only exact field names. Rust's typed DTO parser rejects duplicate
// known fields, while unknown fields are ignored.
func typedObject(body []byte, fields ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return nil, errDocument
	}
	values := make(map[string]json.RawMessage)
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, errDocument
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		for _, field := range fields {
			if key == field {
				if _, present := values[key]; present {
					return nil, errDocument
				}
				values[key] = value
				break
			}
		}
	}
	if close, err := dec.Token(); err != nil || close != json.Delim('}') {
		return nil, errDocument
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errDocument
	}
	return values, nil
}

func decodeField(data json.RawMessage, output any, required bool) error {
	if len(data) == 0 {
		if required {
			return errDocument
		}
		return nil
	}
	if bytes.Equal(data, []byte("null")) {
		return errDocument
	}
	return json.Unmarshal(data, output)
}

func decodeNullable(data json.RawMessage, output any) error {
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, output)
}
