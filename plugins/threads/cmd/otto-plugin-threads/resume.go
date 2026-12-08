package main

import (
	"errors"
	"strings"
)

const maxResumeDiagnosticBytes = 4096

type claudeResumeRequest struct {
	Diagnostic string `json:"diagnostic"`
}

type claudeResumeDecision struct {
	Action    string `json:"action"`
	MissingAt *int   `json:"missing_at,omitempty"`
}

func (req claudeResumeRequest) decision() (claudeResumeDecision, error) {
	if req.Diagnostic == "" || len(req.Diagnostic) > maxResumeDiagnosticBytes {
		return claudeResumeDecision{}, errors.New("invalid Claude resume diagnostic")
	}
	for _, marker := range [...]string{"no conversation found", "session not found", "no such session"} {
		if offset := strings.Index(req.Diagnostic, marker); offset >= 0 {
			return claudeResumeDecision{Action: "skip_retry", MissingAt: &offset}, nil
		}
	}
	return claudeResumeDecision{Action: "retry"}, nil
}
