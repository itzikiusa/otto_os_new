package resources

import "strconv"

// RolloutInput contains the CRD fields used by the rollout table. The host
// keeps selectors and inventory metadata with the authorized cluster result.
type RolloutInput struct {
	Desired      *int64   `json:"desired"`
	Ready        int64    `json:"ready"`
	Updated      int64    `json:"updated"`
	Available    int64    `json:"available"`
	Paused       bool     `json:"paused"`
	Phase        string   `json:"phase"`
	Canary       bool     `json:"canary"`
	BlueGreen    bool     `json:"blue_green"`
	Steps        int      `json:"steps"`
	CurrentStep  int64    `json:"current_step"`
	Weight       *int64   `json:"weight"`
	Message      *string  `json:"message"`
	WorkloadKind string   `json:"workload_kind"`
	WorkloadName string   `json:"workload_name"`
	Images       []string `json:"images"`
}

type RolloutRowFields struct {
	Status string            `json:"status"`
	Ready  string            `json:"ready"`
	Health string            `json:"health"`
	Extra  map[string]string `json:"extra"`
	Images []string          `json:"images,omitempty"`
}

func Rollouts(inputs []RolloutInput) []RolloutRowFields {
	rows := make([]RolloutRowFields, 0, len(inputs))
	for _, input := range inputs {
		rows = append(rows, rollout(input))
	}
	return rows
}

func rollout(input RolloutInput) RolloutRowFields {
	desired := int64(1)
	if input.Desired != nil {
		desired = *input.Desired
	}
	desiredText := strconv.FormatInt(desired, 10)
	readyText := strconv.FormatInt(input.Ready, 10)
	extra := map[string]string{
		"strategy":  "unknown",
		"phase":     input.Phase,
		"paused":    strconv.FormatBool(input.Paused),
		"desired":   desiredText,
		"updated":   strconv.FormatInt(input.Updated, 10),
		"ready":     readyText,
		"available": strconv.FormatInt(input.Available, 10),
	}
	switch {
	case input.Canary:
		extra["strategy"] = "canary"
		extra["step"] = strconv.FormatInt(input.CurrentStep, 10) + "/" + strconv.Itoa(input.Steps)
	case input.BlueGreen:
		extra["strategy"] = "blueGreen"
	}
	if input.Weight != nil {
		extra["weight"] = strconv.FormatInt(*input.Weight, 10)
	}
	if input.Message != nil {
		extra["message"] = *input.Message
	}
	if input.WorkloadKind != "" && input.WorkloadName != "" {
		extra["workload_ref"] = input.WorkloadKind + "/" + input.WorkloadName
	}
	status, health := rolloutStatus(input.Phase, desired, input.Paused)
	return RolloutRowFields{
		Status: status, Ready: readyText + "/" + desiredText, Health: health,
		Extra: extra, Images: rolloutImages(input.Images),
	}
}

func rolloutStatus(phase string, desired int64, paused bool) (string, string) {
	if phase == "" {
		switch {
		case desired == 0:
			return "ScaledDown", "warn"
		case paused:
			return "Paused", "warn"
		default:
			return "Unknown", "warn"
		}
	}
	switch phase {
	case "Healthy":
		return phase, "ok"
	case "Degraded":
		return phase, "bad"
	case "Progressing":
		return phase, "progressing"
	default:
		return phase, "warn"
	}
}

func rolloutImages(images []string) []string {
	seen := make(map[string]struct{}, len(images))
	var ordered []string
	for _, image := range images {
		if _, ok := seen[image]; ok {
			continue
		}
		seen[image] = struct{}{}
		ordered = append(ordered, image)
	}
	return ordered
}
