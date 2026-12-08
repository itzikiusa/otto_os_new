package history

import (
	"errors"
	"strings"
	"time"
	"unicode"
)

func invalid(detail string) error { return errors.New(detail) }

type CommitInfo struct {
	SHA      string    `json:"sha"`
	ShortSHA string    `json:"short_sha"`
	Author   string    `json:"author"`
	Date     time.Time `json:"date"`
	Subject  string    `json:"subject"`
	Parents  []string  `json:"parents"`
	Refs     []string  `json:"refs"`
}
type LogOptions struct {
	Limit       uint32
	Skip        uint32
	All         bool
	Path        *string
	Follow      bool
	Grep        *string
	Author      *string
	Until       *string
	NativeGraph bool
}

func guardRef(value string) error {
	if strings.HasPrefix(strings.TrimLeftFunc(value, unicode.IsSpace), "-") {
		return invalid("refusing option-like git argument '" + value + "'")
	}
	if strings.ContainsAny(value, "\x00\n\r") {
		return invalid("git argument contains a control character")
	}
	return nil
}
func guardPath(value string) error {
	if value == "" {
		return invalid("path must not be empty")
	}
	if strings.ContainsAny(value, "\x00\n\r") {
		return invalid("path contains a control character")
	}
	return nil
}
func ptr(value string) *string { return &value }
