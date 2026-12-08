package dbhttp

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"time"
)

type MongoshInfo struct {
	Available bool    `json:"available"`
	Version   *string `json:"version,omitempty"`
}
type mongoshProbe struct {
	gate    chan struct{}
	command func(context.Context) *exec.Cmd
	now     func() time.Time
	timeout time.Duration
	at      time.Time
	cached  *MongoshInfo
}

func newMongoshProbe(command func(context.Context) *exec.Cmd, now func() time.Time) *mongoshProbe {
	return &mongoshProbe{gate: make(chan struct{}, 1), command: command, now: now, timeout: 10 * time.Second}
}

var processMongoshProbe = newMongoshProbe(func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "mongosh", "--version") }, time.Now)

func copyMongoshInfo(value MongoshInfo) MongoshInfo {
	if value.Version != nil {
		version := *value.Version
		value.Version = &version
	}
	return value
}
func (p *mongoshProbe) get(ctx context.Context) MongoshInfo {
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return MongoshInfo{}
	}
	defer func() { <-p.gate }()
	if p.cached != nil && p.now().Sub(p.at) < 60*time.Second {
		return copyMongoshInfo(*p.cached)
	}
	run, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	command := p.command(run)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = io.Discard
	info := MongoshInfo{}
	if e := command.Run(); e == nil {
		info.Available = true
		line, _, _ := strings.Cut(strings.ToValidUTF8(output.String(), "\uFFFD"), "\n")
		line = strings.TrimSpace(line)
		if line != "" {
			info.Version = &line
		}
	}
	if ctx.Err() == nil {
		value := copyMongoshInfo(info)
		p.cached = &value
		p.at = p.now()
	}
	return info
}
