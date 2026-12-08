package format

import (
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strings"
)

// SuggestFromSnapshot uses only already-authorized cached schema metadata. The
// substring table preference intentionally preserves the source's cheap hint.
func SuggestFromSnapshot(unknown Name, snap *model.SchemaSnapshot, statement string) []string {
	if snap == nil {
		return []string{}
	}
	candidates := []Candidate{}
	stmt := strings.ToLower(statement)
	for _, object := range snap.Objects {
		if unknown.Kind == "table" {
			candidates = append(candidates, Candidate{object.Name, false})
		} else if unknown.Kind == "column" {
			preferred := strings.Contains(stmt, strings.ToLower(object.Name))
			for _, field := range object.Fields {
				candidates = append(candidates, Candidate{field.Name, preferred})
			}
		}
	}
	return NearestNames(unknown.Name, candidates)
}
