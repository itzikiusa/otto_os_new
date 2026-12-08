package graph

import "strings"

type labels struct {
	ids    map[string]uint16
	values []string
}

func newLabels() labels {
	return labels{ids: make(map[string]uint16), values: make([]string, 0)}
}

func (table *labels) put(value string) (uint16, bool) {
	if id, exists := table.ids[value]; exists {
		return id, false
	}
	id := uint16(len(table.values))
	table.ids[value] = id
	table.values = append(table.values, value)
	return id, true
}

func compact(nodes []node, edges []nodePair) Payload {
	count := len(nodes)
	result := Payload{
		Paths:      make([]string, count),
		Titles:     make([]string, count),
		Types:      make([]uint16, count),
		Services:   make([]uint16, count),
		TagOffsets: make([]uint32, count+1),
		TagIDs:     make([]uint16, 0),
		Flags:      make([]uint16, count),
		Edges:      make([]uint32, 2*len(edges)),
	}
	types, services, tags := newLabels(), newLabels(), newLabels()
	casings := make([]map[string]int, 0)
	for i, item := range nodes {
		result.Paths[i] = item.path
		result.Titles[i] = item.title
		result.Flags[i] = uint16(item.flags)
		result.Services[i], _ = services.put(item.service)
		display := strings.TrimSpace(item.noteType)
		if display == "" {
			display = "untyped"
		}
		typeID, fresh := types.put(lower(display))
		if fresh {
			casings = append(casings, make(map[string]int))
		}
		casings[typeID][display]++
		result.Types[i] = typeID
		for _, tag := range item.tags {
			tagID, _ := tags.put(tag)
			result.TagIDs = append(result.TagIDs, tagID)
		}
		result.TagOffsets[i+1] = uint32(len(result.TagIDs))
	}
	for i, counts := range casings {
		best, frequency := "", 0
		for candidate, count := range counts {
			if count > frequency || count == frequency && candidate < best {
				best, frequency = candidate, count
			}
		}
		types.values[i] = best
	}
	for i, edge := range edges {
		result.Edges[2*i], result.Edges[2*i+1] = edge.source, edge.target
	}
	result.TypeLabels, result.ServiceLabels, result.TagLabels = types.values, services.values, tags.values
	return result
}
