package daemon

import (
	"encoding/json"

	"otto/internal/core"
)

type jenkinsParameter struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Description string          `json:"description"`
	Default     json.RawMessage `json:"default,omitempty"`
	Choices     []string        `json:"choices,omitempty"`
}

func parseJenkinsParameters(raw []byte) ([]jenkinsParameter, error) {
	var document json.RawMessage
	if json.Unmarshal(raw, &document) != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "Jenkins answered the job parameter request with unexpected JSON."}
	}
	params := make([]jenkinsParameter, 0)
	for _, property := range jenkinsJSONArray(jenkinsJSONObject(document)["property"]) {
		for _, definition := range jenkinsJSONArray(jenkinsJSONObject(property)["parameterDefinitions"]) {
			row := jenkinsJSONObject(definition)
			p := jenkinsParameter{
				Name: jenkinsJSONString(row["name"]), Kind: jenkinsJSONString(row["type"]),
				Description: jenkinsJSONString(row["description"]),
			}
			switch p.Kind {
			case "StringParameterDefinition":
				p.Kind = "string"
			case "TextParameterDefinition":
				p.Kind = "text"
			case "BooleanParameterDefinition":
				p.Kind = "boolean"
			case "ChoiceParameterDefinition":
				p.Kind = "choice"
			case "PasswordParameterDefinition":
				p.Kind = "password"
			}
			if p.Kind != "password" {
				p.Default = jenkinsJSONObject(row["defaultParameterValue"])["value"]
			}
			for _, choice := range jenkinsJSONArray(row["choices"]) {
				var value *string
				if json.Unmarshal(choice, &value) == nil && value != nil {
					p.Choices = append(p.Choices, *value)
				}
			}
			params = append(params, p)
		}
	}
	return params, nil
}

func jenkinsJSONObject(raw json.RawMessage) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func jenkinsJSONArray(raw json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func jenkinsJSONString(raw json.RawMessage) string {
	var out string
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out
}
