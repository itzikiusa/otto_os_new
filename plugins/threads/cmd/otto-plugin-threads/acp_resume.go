package main

import "errors"

type acpResumeAddressRequest struct {
	Cwd       string `json:"cwd"`
	SessionID string `json:"session_id"`
}

type acpResumeAddress struct {
	Cwd       string `json:"cwd"`
	SessionID string `json:"sessionId"`
}

func (req acpResumeAddressRequest) address() (acpResumeAddress, error) {
	if req.Cwd == "" || req.SessionID == "" || len(req.Cwd)+len(req.SessionID) > 4096 {
		return acpResumeAddress{}, errors.New("invalid ACP resume address")
	}
	return acpResumeAddress{Cwd: req.Cwd, SessionID: req.SessionID}, nil
}
