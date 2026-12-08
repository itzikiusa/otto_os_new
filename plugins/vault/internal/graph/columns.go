package graph

import "errors"

// Columns is the compact transport for a read-only host snapshot. The host
// sends the original row order without repeating a field name for every row.
type Columns struct {
	Paths        []string `json:"paths"`
	Titles       []string `json:"titles"`
	Types        []string `json:"types"`
	Reserved     []bool   `json:"reserved"`
	LinkSources  []string `json:"link_sources"`
	LinkTargets  []string `json:"link_targets"`
	TagPaths     []string `json:"tag_paths"`
	TagValues    []string `json:"tag_values"`
	GhostSources []string `json:"ghost_sources"`
	GhostTargets []string `json:"ghost_targets"`
}

func (columns *Columns) Project(options Options) (Payload, error) {
	n := len(columns.Paths)
	if len(columns.Titles) != n || len(columns.Types) != n || len(columns.Reserved) != n ||
		len(columns.LinkSources) != len(columns.LinkTargets) || len(columns.TagPaths) != len(columns.TagValues) ||
		len(columns.GhostSources) != len(columns.GhostTargets) {
		return Payload{}, errors.New("invalid Vault graph column lengths")
	}
	input := projectionRows{
		notes: rowView[Note]{count: n, fromColumns: func(i int) Note {
			return Note{Path: columns.Paths[i], Title: columns.Titles[i], Type: columns.Types[i], Reserved: columns.Reserved[i]}
		}},
		edges: rowView[Edge]{count: len(columns.LinkSources), fromColumns: func(i int) Edge {
			return Edge{Source: columns.LinkSources[i], Target: columns.LinkTargets[i]}
		}},
		tags: rowView[NoteTag]{count: len(columns.TagPaths), fromColumns: func(i int) NoteTag {
			return NoteTag{Path: columns.TagPaths[i], Tag: columns.TagValues[i]}
		}},
		ghosts: rowView[Edge]{count: len(columns.GhostSources), fromColumns: func(i int) Edge {
			return Edge{Source: columns.GhostSources[i], Target: columns.GhostTargets[i]}
		}},
	}
	return project(input, options)
}
