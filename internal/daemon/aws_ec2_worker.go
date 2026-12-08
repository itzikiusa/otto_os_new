package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/aws"
	"otto/internal/aws/normalize"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const (
	awsEC2WorkerSwitch   = "OTTO_ENABLE_AWS_EC2_LIST_WORKER"
	awsEC2WorkerFrame    = 16 << 20
	awsEC2WorkerMaxPages = 20
)

func selectedAWSEC2Projector(packages *spa.FirstPartyPluginUI, temporary string) aws.EC2ListProjector {
	if packages == nil {
		return nil
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, fetch aws.EC2PageSource) ([]normalize.EC2Instance, bool) {
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return nil, false
		}
		selected, found := packages.ResolveActive("aws")
		if !found || selected.Worker.Path == "" || ctx.Err() != nil {
			return nil, false
		}
		unchanged := func() bool {
			current, found := packages.ResolveActive("aws")
			return found && current.Version == selected.Version && current.Worker == selected.Worker &&
				current.UIManifestSHA256 == selected.UIManifestSHA256
		}
		rows, err := telemetry.MeasureResult(ctx, "plugin.aws.ec2_describe_instances", func(ctx context.Context) ([]normalize.EC2Instance, error) {
			rows, ok := runAWSEC2Worker(ctx, temporary, selected.Worker, func() (string, bool, bool) {
				if !unchanged() {
					return "", false, false
				}
				return fetch()
			})
			if !ok || ctx.Err() != nil || !unchanged() {
				return nil, errors.New("selected AWS EC2 worker result unavailable")
			}
			return rows, nil
		})
		return rows, err == nil
	}
}

type awsEC2PageReply struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	Page    int    `json:"page"`
	XML     string `json:"xml"`
}

type awsEC2WorkerReply struct {
	Version   int                     `json:"version"`
	Kind      string                  `json:"kind"`
	Page      *int                    `json:"page"`
	Instances []normalize.EC2Instance `json:"instances"`
}

func runAWSEC2Worker(ctx context.Context, temporary string, worker spa.VerifiedFirstPartyWorker, fetch aws.EC2PageSource) ([]normalize.EC2Instance, bool) {
	dir, err := os.MkdirTemp(temporary, "aws-ec2-")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "worker")
	if copyVerifiedSavedPlanner(worker, program) != nil || ctx.Err() != nil {
		return nil, false
	}
	child, stop := context.WithTimeout(ctx, aws.NativeTimeout)
	defer stop()
	cmd := exec.CommandContext(child, program)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C", "LC_ALL=C"}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 250 * time.Millisecond
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, false
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	defer stdout.Close()
	if cmd.Start() != nil {
		return nil, false
	}
	waited := false
	defer func() {
		if !waited {
			stop()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if _, err = io.WriteString(stdin, "{\"version\":1,\"input\":{\"operation\":\"ec2_describe_instances\"}}\n"); err != nil {
		return nil, false
	}
	frames := bufio.NewScanner(stdout)
	frames.Buffer(make([]byte, 4096), awsEC2WorkerFrame)
	more := true
	for page := 0; page <= awsEC2WorkerMaxPages && frames.Scan(); page++ {
		if child.Err() != nil {
			return nil, false
		}
		reply, valid := decodeAWSEC2WorkerReply(frames.Bytes())
		if !valid {
			return nil, false
		}
		switch reply.Kind {
		case "fetch":
			if !more || page == awsEC2WorkerMaxPages || reply.Page == nil || *reply.Page != page || reply.Instances != nil {
				return nil, false
			}
			body, next, ok := fetch()
			if !ok || child.Err() != nil {
				return nil, false
			}
			more = next
			wire, err := json.Marshal(awsEC2PageReply{Version: 1, Kind: "page", Page: page, XML: body})
			if err != nil || len(wire)+1 > awsEC2WorkerFrame {
				return nil, false
			}
			if _, err := stdin.Write(append(wire, '\n')); err != nil {
				return nil, false
			}
		case "result":
			if more || reply.Page != nil || reply.Instances == nil {
				return nil, false
			}
			for _, instance := range reply.Instances {
				if instance.InstanceID == "" || instance.State == "" || instance.Tags == nil {
					return nil, false
				}
			}
			if stdin.Close() != nil || frames.Scan() || frames.Err() != nil {
				return nil, false
			}
			err = cmd.Wait()
			waited = true
			return reply.Instances, err == nil && child.Err() == nil
		default:
			return nil, false
		}
	}
	return nil, false
}

func decodeAWSEC2WorkerReply(frame []byte) (awsEC2WorkerReply, bool) {
	if _, unique := uniqueSavedPlanObject(frame); !unique {
		return awsEC2WorkerReply{}, false
	}
	var reply awsEC2WorkerReply
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reply); err != nil || reply.Version != 1 {
		return awsEC2WorkerReply{}, false
	}
	return reply, true
}
