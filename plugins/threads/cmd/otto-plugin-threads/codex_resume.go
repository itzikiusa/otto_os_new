package main

import "errors"

type codexResumeRequest struct {
	Cwd            string  `json:"cwd"`
	ThreadID       string  `json:"thread_id"`
	Model          *string `json:"model"`
	ApprovalPolicy string  `json:"approval_policy"`
	Sandbox        string  `json:"sandbox"`
}

type codexResumeParams struct {
	Cwd            string  `json:"cwd"`
	ThreadID       string  `json:"threadId"`
	Model          *string `json:"model,omitempty"`
	ApprovalPolicy string  `json:"approvalPolicy"`
	Sandbox        string  `json:"sandbox"`
	ExcludeTurns   bool    `json:"excludeTurns"`
}

func (req codexResumeRequest) params() (codexResumeParams, error) {
	modelSize := 0
	if req.Model != nil {
		modelSize = len(*req.Model)
	}
	if req.Cwd == "" || req.ThreadID == "" || len(req.Cwd)+len(req.ThreadID)+modelSize > 4096 {
		return codexResumeParams{}, errors.New("invalid Codex resume fields")
	}
	switch req.ApprovalPolicy {
	case "untrusted", "on-request", "never":
	default:
		return codexResumeParams{}, errors.New("invalid Codex resume approval policy")
	}
	switch req.Sandbox {
	case "read-only", "workspace-write", "danger-full-access":
	default:
		return codexResumeParams{}, errors.New("invalid Codex resume sandbox")
	}
	return codexResumeParams{
		Cwd:            req.Cwd,
		ThreadID:       req.ThreadID,
		Model:          req.Model,
		ApprovalPolicy: req.ApprovalPolicy,
		Sandbox:        req.Sandbox,
		ExcludeTurns:   true,
	}, nil
}
