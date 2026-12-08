package gitread

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const installedGitFrameLimit = 4 << 20

func installedGitEnvironment() []string {
	git, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(git) {
		return nil
	}
	env := []string{"PATH=" + filepath.Dir(git), "OTTO_GIT_IN_WORKER_GROUP=1", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1"}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM":
			env = append(env, item)
		default:
			if strings.HasPrefix(key, "GIT_") {
				return nil
			}
		}
	}
	return env
}

func ConfigureInstalledGitCommand(cmd *exec.Cmd, frame []byte) *InstalledGitReply {
	env := installedGitEnvironment()
	if env == nil {
		return nil
	}
	cmd.Dir = filepath.Dir(cmd.Path)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	output := new(InstalledGitReply)
	cmd.Stdout = output
	return output
}

type InstalledGitReply struct{ buffer bytes.Buffer }

func (out *InstalledGitReply) Write(p []byte) (int, error) {
	if len(p) > installedGitFrameLimit-out.buffer.Len() {
		return 0, errors.New("installed Git reply exceeds limit")
	}
	return out.buffer.Write(p)
}

func (out *InstalledGitReply) Frame() []byte {
	wire := out.buffer.Bytes()
	if !bytes.HasSuffix(wire, []byte("\n")) || bytes.ContainsAny(wire[:len(wire)-1], "\r\n") {
		return nil
	}
	return wire
}
