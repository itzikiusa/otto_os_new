// Package activitymodel contains shared activity domain records.
package activitymodel

import (
	"encoding/json"
	"fmt"
)

// TrailSource mirrors domain::TrailSource.
type TrailSource string

const (
	TrailSourceUser  TrailSource = "user"
	TrailSourceAgent TrailSource = "agent"
	TrailSourceOtto  TrailSource = "otto"
)

func (v TrailSource) valid() bool {
	switch v {
	case TrailSourceUser, TrailSourceAgent, TrailSourceOtto:
		return true
	}
	return false
}
func (v TrailSource) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid TrailSource %q", v)
	}
	return json.Marshal(string(v))
}
func (v *TrailSource) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := TrailSource(text)
	if !value.valid() {
		return fmt.Errorf("invalid TrailSource %q", text)
	}
	*v = value
	return nil
}

// TrailKind mirrors domain::TrailKind.
type TrailKind string

const (
	TrailKindSession TrailKind = "session"
	TrailKindPrompt  TrailKind = "prompt"
	TrailKindSkill   TrailKind = "skill"
	TrailKindCommand TrailKind = "command"
	TrailKindTool    TrailKind = "tool"
	TrailKindFile    TrailKind = "file"
	TrailKindWeb     TrailKind = "web"
	TrailKindTask    TrailKind = "task"
	TrailKindNote    TrailKind = "note"
	TrailKindOther   TrailKind = "other"
)

func (v TrailKind) valid() bool {
	switch v {
	case TrailKindSession, TrailKindPrompt, TrailKindSkill, TrailKindCommand, TrailKindTool, TrailKindFile, TrailKindWeb, TrailKindTask, TrailKindNote, TrailKindOther:
		return true
	}
	return false
}
func (v TrailKind) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid TrailKind %q", v)
	}
	return json.Marshal(string(v))
}
func (v *TrailKind) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := TrailKind(text)
	if !value.valid() {
		return fmt.Errorf("invalid TrailKind %q", text)
	}
	*v = value
	return nil
}

// TrailLevel mirrors domain::TrailLevel.
type TrailLevel string

const (
	TrailLevelInfo  TrailLevel = "info"
	TrailLevelWarn  TrailLevel = "warn"
	TrailLevelError TrailLevel = "error"
)

func (v TrailLevel) valid() bool {
	switch v {
	case TrailLevelInfo, TrailLevelWarn, TrailLevelError:
		return true
	}
	return false
}
func (v TrailLevel) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid TrailLevel %q", v)
	}
	return json.Marshal(string(v))
}
func (v *TrailLevel) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := TrailLevel(text)
	if !value.valid() {
		return fmt.Errorf("invalid TrailLevel %q", text)
	}
	*v = value
	return nil
}

// TaskStatus mirrors domain::TaskStatus.
type TaskStatus string

const (
	TaskStatusPending    TaskStatus = "pending"
	TaskStatusInProgress TaskStatus = "in_progress"
	TaskStatusCompleted  TaskStatus = "completed"
	TaskStatusBlocked    TaskStatus = "blocked"
	TaskStatusCancelled  TaskStatus = "cancelled"
)

func (v TaskStatus) valid() bool {
	switch v {
	case TaskStatusPending, TaskStatusInProgress, TaskStatusCompleted, TaskStatusBlocked, TaskStatusCancelled:
		return true
	}
	return false
}
func (v TaskStatus) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid TaskStatus %q", v)
	}
	return json.Marshal(string(v))
}
func (v *TaskStatus) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := TaskStatus(text)
	if !value.valid() {
		return fmt.Errorf("invalid TaskStatus %q", text)
	}
	*v = value
	return nil
}

func ParseTrailSource(s string) (TrailSource, bool) { v := TrailSource(s); return v, v.valid() }
func ParseTrailKind(s string) (TrailKind, bool)     { v := TrailKind(s); return v, v.valid() }
func ParseTrailLevel(s string) (TrailLevel, bool)   { v := TrailLevel(s); return v, v.valid() }
func ParseTaskStatus(s string) (TaskStatus, bool) {
	if s == "done" {
		s = "completed"
	}
	if s == "canceled" {
		s = "cancelled"
	}
	v := TaskStatus(s)
	return v, v.valid()
}
