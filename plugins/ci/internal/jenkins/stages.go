package jenkins

import "strings"

type stages struct {
	Source string  `json:"source"`
	Stages []stage `json:"stages"`
}

type stage struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	StartMS    int64   `json:"start_ms"`
	DurationMS int64   `json:"duration_ms"`
	Children   []stage `json:"children"`
}

func projectStages(body string, graph bool) (stages, error) {
	value, err := decodeValue(body)
	if err != nil {
		return stages{}, err
	}
	document := object(value)
	if graph {
		return stages{Source: "graph_view", Stages: stageRows(array(object(document["data"])["stages"]), true)}, nil
	}
	return stages{Source: "stage_view", Stages: stageRows(array(document["stages"]), false)}, nil
}

func stageRows(values []any, graph bool) []stage {
	rows := make([]stage, 0, len(values))
	for _, value := range values {
		row := object(value)
		result := stage{
			ID:      stringValue(row["id"]),
			Name:    stringValue(row["name"]),
			StartMS: intValue(row["startTimeMillis"]),
		}
		if graph {
			result.Status = lowerStageStatus(stringValue(row["state"]))
			result.DurationMS = intValue(row["totalDurationMillis"])
			result.Children = stageRows(array(row["children"]), true)
		} else {
			result.Status = stageViewStatus(stringValue(row["status"]))
			result.DurationMS = intValue(row["durationMillis"])
			result.Children = []stage{}
		}
		rows = append(rows, result)
	}
	return rows
}

func stageViewStatus(status string) string {
	switch status {
	case "IN_PROGRESS":
		return "running"
	case "NOT_EXECUTED":
		return "skipped"
	case "PAUSED_PENDING_INPUT":
		return "paused"
	default:
		return lowerStageStatus(status)
	}
}

func lowerStageStatus(status string) string {
	return strings.Map(func(ch rune) rune {
		if 'A' <= ch && ch <= 'Z' {
			return ch + ('a' - 'A')
		}
		return ch
	}, status)
}
