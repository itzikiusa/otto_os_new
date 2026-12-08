package k8s

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"strings"
)

const DefaultPodShell = "command -v bash >/dev/null && exec bash || exec sh"

type ExecRequest struct {
	WorkspaceID string   `json:"workspace_id"`
	NS          string   `json:"ns"`
	Pod         string   `json:"pod"`
	Container   *string  `json:"container"`
	Command     []string `json:"command"`
}
type K9sRequest struct {
	WorkspaceID string  `json:"workspace_id"`
	NS          *string `json:"ns"`
}

// Spawner must be backed by the host's actual managed connection-session
// manager. Command planning never creates placeholder sessions.
type Spawner interface {
	SpawnCommand(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error)
}

func ExecSpec(k *Kubectl, req ExecRequest) (pty.CommandSpec, error) {
	ns, pod := strings.TrimSpace(req.NS), strings.TrimSpace(req.Pod)
	if ns == "" || pod == "" {
		return pty.CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "ns and pod are required"}
	}
	if e := ValidateName("namespace", ns); e != nil {
		return pty.CommandSpec{}, e
	}
	if e := ValidateName("pod", pod); e != nil {
		return pty.CommandSpec{}, e
	}
	args := k.ArgvStream("-n", ns, "exec", "-it", pod)
	if req.Container != nil {
		if c := strings.TrimSpace(*req.Container); c != "" {
			if e := ValidateName("container", c); e != nil {
				return pty.CommandSpec{}, e
			}
			args = append(args, "--container="+c)
		}
	}
	args = append(args, "--")
	if len(req.Command) > 0 {
		args = append(args, req.Command...)
	} else {
		args = append(args, "sh", "-c", DefaultPodShell)
	}
	return pty.CommandSpec{Program: k.Program, Args: args, Env: append([][2]string(nil), k.Env...)}, nil
}
func K9sSpec(program string, cluster Cluster, env [][2]string, ns *string) pty.CommandSpec {
	args := BaseArgsStream(cluster)
	var namespace *string
	if ns != nil {
		if s := strings.TrimSpace(*ns); s != "" {
			namespace = &s
		}
	}
	if namespace == nil {
		namespace = cluster.DefaultNamespace
	}
	if namespace != nil {
		args = append(args, "-n", *namespace)
	}
	return pty.CommandSpec{Program: program, Args: args, Env: append([][2]string(nil), env...)}
}
