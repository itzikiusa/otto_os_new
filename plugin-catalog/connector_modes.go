package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

var knownConnectorModes = [...]string{
	"redis", "mongodb", "postgres", "mysql", "clickhouse", "ssh", "sftp", "kafka",
}

// A nil slice means the descriptor omitted the field and declares no modes.
type connectorModes []string

func (m *connectorModes) UnmarshalJSON(data []byte) error {
	if *m != nil {
		return errors.New("duplicate connector_modes field")
	}
	var values []string
	if err := json.Unmarshal(data, &values); err != nil || values == nil {
		return errors.New("connector_modes must be an array of mode names")
	}
	*m = values
	return nil
}

func validateConnectorModes(slug string, modes connectorModes) error {
	if modes == nil {
		return nil
	}
	if slug != "connectors" {
		return errors.New("only Connectors packages can declare connector_modes")
	}
	if len(modes) > len(knownConnectorModes) {
		return fmt.Errorf("connector_modes can contain at most %d modes", len(knownConnectorModes))
	}
	seen := make(map[string]bool, len(modes))
	for _, mode := range modes {
		if !slices.Contains(knownConnectorModes[:], mode) {
			return fmt.Errorf("unknown connector mode %q", mode)
		}
		if seen[mode] {
			return fmt.Errorf("duplicate connector mode %q", mode)
		}
		seen[mode] = true
	}
	return nil
}
