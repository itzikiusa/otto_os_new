package reportmodel

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
)

type AttributionDimension string

const (
	Repo      AttributionDimension = "repo"
	Branch    AttributionDimension = "branch"
	PR        AttributionDimension = "pr"
	Story     AttributionDimension = "story"
	SwarmTask AttributionDimension = "swarm_task"
	Workflow  AttributionDimension = "workflow"
	Channel   AttributionDimension = "channel"
	Review    AttributionDimension = "review"
	Origin    AttributionDimension = "origin"
)

var attributionVariants = []string{"repo", "branch", "pr", "story", "swarm_task", "workflow", "channel", "review", "origin"}

func ParseAttributionDimension(s string) (AttributionDimension, bool) {
	for _, name := range attributionVariants {
		if s == name {
			return AttributionDimension(s), true
		}
	}
	return "", false
}
func (d AttributionDimension) Column() string {
	switch d {
	case Repo:
		return "repo_id"
	case Branch:
		return "branch"
	case PR:
		return "pr_number"
	case Story:
		return "story_id"
	case SwarmTask:
		return "swarm_task_id"
	case Workflow:
		return "workflow_id"
	case Channel:
		return "channel"
	case Review:
		return "review_id"
	case Origin:
		return "origin"
	}
	return ""
}
func (d *AttributionDimension) UnmarshalJSON(raw []byte) error {
	name, err := serdejson.ParseEnum(raw, attributionVariants)
	if err == nil {
		*d = AttributionDimension(name)
	}
	return err
}
func (d AttributionDimension) MarshalJSON() ([]byte, error) {
	if _, ok := ParseAttributionDimension(string(d)); !ok {
		return nil, fmt.Errorf("unknown attribution dimension %q", d)
	}
	return json.Marshal(string(d))
}

type TailerState string

const (
	Running  TailerState = "running"
	Retrying TailerState = "retrying"
	Stopped  TailerState = "stopped"
)

var tailerVariants = []string{"running", "retrying", "stopped"}

func (s *TailerState) UnmarshalJSON(raw []byte) error {
	name, err := serdejson.ParseEnum(raw, tailerVariants)
	if err == nil {
		*s = TailerState(name)
	}
	return err
}
func (s TailerState) MarshalJSON() ([]byte, error) {
	for _, v := range tailerVariants {
		if string(s) == v {
			return json.Marshal(v)
		}
	}
	return nil, fmt.Errorf("unknown tailer state %q", s)
}
