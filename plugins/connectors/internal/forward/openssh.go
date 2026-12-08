package forward

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// OpenSSHControl addresses the verified private socket of one already
// authenticated master. The host supplies the master socket and target.
type OpenSSHControl struct {
	Socket string
	Target string
}

func (c OpenSSHControl) Forward(ctx context.Context, spec string) error {
	return c.run(ctx, "forward", spec)
}

func (c OpenSSHControl) Cancel(ctx context.Context, spec string) error {
	return c.run(ctx, "cancel", spec)
}

func (c OpenSSHControl) run(ctx context.Context, verb, spec string) error {
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-S", c.Socket, "-O", verb, "-L", spec, "--", c.Target)
	stderr, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	detail := strings.TrimSpace(string(stderr))
	if verb == "cancel" && strings.Contains(strings.ToLower(detail), "port not forwarded") {
		return ErrAbsent
	}
	return fmt.Errorf("OpenSSH control %s: %w: %s", verb, err, detail)
}
