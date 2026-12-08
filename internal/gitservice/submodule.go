package gitservice

import (
	"context"
	"strings"
)

type SubmoduleInfo struct {
	Path     string  `json:"path"`
	SHA      string  `json:"sha"`
	State    string  `json:"state"`
	Describe *string `json:"describe"`
	URL      *string `json:"url"`
	Branch   *string `json:"branch"`
}

func ParseSubmodules(text string) []SubmoduleInfo {
	result := []SubmoduleInfo{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		state := "ok"
		switch line[0] {
		case '-':
			state = "uninitialized"
		case '+':
			state = "modified"
		case 'U':
			state = "conflict"
		}
		sha, tail, ok := strings.Cut(strings.TrimLeft(line[1:], " \t"), " ")
		if !ok || sha == "" {
			continue
		}
		path := strings.TrimSpace(tail)
		var describe *string
		if at := strings.LastIndex(tail, " ("); at >= 0 && strings.HasSuffix(tail, ")") {
			path = strings.TrimSpace(tail[:at])
			describe = ptr(tail[at+2 : len(tail)-1])
		}
		if path != "" {
			result = append(result, SubmoduleInfo{Path: path, SHA: sha, State: state, Describe: describe})
		}
	}
	return result
}
func EnrichSubmodules(modules []SubmoduleInfo, config string) {
	byName := map[string]map[string]string{}
	for _, line := range strings.Split(config, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		rest, ok := strings.CutPrefix(key, "submodule.")
		if !ok {
			continue
		}
		at := strings.LastIndex(rest, ".")
		if at < 0 {
			continue
		}
		name, field := rest[:at], rest[at+1:]
		if byName[name] == nil {
			byName[name] = map[string]string{}
		}
		byName[name][field] = value
	}
	for _, entry := range byName {
		path, ok := entry["path"]
		if !ok {
			continue
		}
		for i := range modules {
			if modules[i].Path == path {
				if value, ok := entry["url"]; ok {
					modules[i].URL = ptr(value)
				}
				if value, ok := entry["branch"]; ok {
					modules[i].Branch = ptr(value)
				}
				break
			}
		}
	}
}
func (g *LocalGit) Submodules(ctx context.Context) ([]SubmoduleInfo, error) {
	text, err := g.RunRead(ctx, []string{"submodule", "status"})
	if err != nil {
		return nil, err
	}
	modules := ParseSubmodules(text)
	if len(modules) == 0 {
		return modules, nil
	}
	if config, err := g.Run(ctx, []string{"config", "-f", ".gitmodules", "--list"}); err == nil {
		EnrichSubmodules(modules, config)
	}
	return modules, nil
}
func (g *LocalGit) UpdateSubmodules(ctx context.Context, path *string) (string, error) {
	args := []string{"submodule", "update", "--init", "--recursive"}
	if path != nil {
		args = append(args, "--", *path)
	}
	out, err := g.run(ctx, args, nil, nil, remote)
	if err != nil {
		return "", err
	}
	text := string(out.stdout)
	if strings.TrimSpace(text) == "" {
		text = string(out.stderr)
	}
	return strings.TrimSpace(text), nil
}
func (g *LocalGit) HeadRemotes(ctx context.Context) ([]string, error) {
	out, err := g.RunRead(ctx, []string{"branch", "-r", "--contains", "HEAD", "--format=%(refname:short)%00%(symref)"})
	if err != nil {
		if !g.HeadExists(ctx) {
			return []string{}, nil
		}
		return nil, err
	}
	result := []string{}
	for _, line := range strings.Split(out, "\n") {
		name, symbolic, ok := strings.Cut(line, "\x00")
		if ok && symbolic == "" && strings.TrimSpace(name) != "" {
			result = append(result, strings.TrimSpace(name))
			if len(result) >= 20 {
				break
			}
		}
	}
	return result, nil
}
