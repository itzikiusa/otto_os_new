package browserlive

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type OutwardAction struct {
	WorkspaceID    string  `json:"workspace_id"`
	TabID          string  `json:"tab_id"`
	OwnerID        string  `json:"owner_id"`
	PageOrigin     string  `json:"page_origin"`
	PageTitle      string  `json:"page_title"`
	Method         string  `json:"method"`
	TargetHost     string  `json:"target_host"`
	ScreenshotPath *string `json:"screenshot_path"`
}

func (a OutwardAction) Title() string {
	verb := "send a request"
	switch a.Method {
	case "POST":
		verb = "submit a form"
	case "PUT", "PATCH":
		verb = "update data"
	case "DELETE":
		verb = "delete data"
	}
	return fmt.Sprintf("Browser: %s to %s from %s", verb, a.TargetHost, a.PageOrigin)
}

type LiveAudit struct {
	Action string
	UserID *string
	Target string
	Detail any
}
type LiveHooks interface {
	Audit(context.Context, LiveAudit)
	SessionChanged(LiveSessionInfo)
	InstallProgress(InstallJob)
	RequestApproval(context.Context, OutwardAction) (string, error)
	AwaitApproval(context.Context, string, time.Duration) *bool
}
type NoopHooks struct{}

func (NoopHooks) Audit(context.Context, LiveAudit) {}
func (NoopHooks) SessionChanged(LiveSessionInfo)   {}
func (NoopHooks) InstallProgress(InstallJob)       {}
func (NoopHooks) RequestApproval(context.Context, OutwardAction) (string, error) {
	return "", errors.New("no approval queue")
}
func (NoopHooks) AwaitApproval(context.Context, string, time.Duration) *bool { v := false; return &v }
