package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type rawPort struct {
	IP          string  `json:"IP"`
	PrivatePort uint16  `json:"PrivatePort"`
	PublicPort  *uint16 `json:"PublicPort"`
	Protocol    string  `json:"Type"`
}

type rawContainer struct {
	ID              string            `json:"Id"`
	Names           []string          `json:"Names"`
	Image           string            `json:"Image"`
	ImageID         string            `json:"ImageID"`
	Command         string            `json:"Command"`
	Created         int64             `json:"Created"`
	State           string            `json:"State"`
	Status          string            `json:"Status"`
	Labels          map[string]string `json:"Labels"`
	Ports           []rawPort         `json:"Ports"`
	Mounts          []json.RawMessage `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]json.RawMessage `json:"Networks"`
	} `json:"NetworkSettings"`
}

type portMapping struct {
	IP          string  `json:"ip,omitempty"`
	PrivatePort uint16  `json:"private_port"`
	PublicPort  *uint16 `json:"public_port,omitempty"`
	Protocol    string  `json:"protocol"`
	URL         string  `json:"url,omitempty"`
}

type containerSummary struct {
	ID             string            `json:"id"`
	ShortID        string            `json:"short_id"`
	Name           string            `json:"name"`
	Image          string            `json:"image"`
	ImageID        string            `json:"image_id"`
	Command        string            `json:"command"`
	Created        int64             `json:"created"`
	State          string            `json:"state"`
	Status         string            `json:"status"`
	Health         string            `json:"health,omitempty"`
	ComposeProject *string           `json:"compose_project,omitempty"`
	ComposeService *string           `json:"compose_service,omitempty"`
	Ports          []portMapping     `json:"ports"`
	Labels         map[string]string `json:"labels"`
	Networks       []string          `json:"networks"`
	MountsCount    int               `json:"mounts_count"`
}

type stackSummary struct {
	Project      string   `json:"project"`
	WorkingDir   *string  `json:"working_dir,omitempty"`
	ConfigFiles  *string  `json:"config_files,omitempty"`
	Running      int      `json:"running"`
	Total        int      `json:"total"`
	ContainerIDs []string `json:"container_ids"`
}

type listResponse struct {
	Containers []containerSummary `json:"containers"`
	Stacks     []stackSummary     `json:"stacks"`
	Truncated  bool               `json:"truncated"`
}

func parseList(body []byte) (listResponse, error) {
	var input []*rawContainer
	if err := json.Unmarshal(body, &input); err != nil {
		return listResponse{}, err
	}
	if input == nil {
		return listResponse{}, errors.New("expected Docker container array")
	}
	rows := make([]containerSummary, 0, len(input))
	for _, item := range input {
		if item == nil {
			return listResponse{}, errors.New("invalid empty Docker container entry")
		}
		rows = append(rows, summarize(*item))
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.State == "running") != (b.State == "running") {
			return a.State == "running"
		}
		if a.Created != b.Created {
			return a.Created > b.Created
		}
		return a.Name < b.Name
	})
	return listResponse{Containers: rows, Stacks: composeStacks(rows)}, nil
}

func summarize(raw rawContainer) containerSummary {
	id := strings.TrimSpace(raw.ID)
	short := []rune(strings.TrimPrefix(id, "sha256:"))
	shortID := string(short[:min(len(short), 12)])
	name := shortID
	if len(raw.Names) > 0 {
		if display := strings.TrimLeft(strings.TrimSpace(raw.Names[0]), "/"); display != "" {
			name = display
		}
	}
	status, state := strings.TrimSpace(raw.Status), asciiLower(strings.TrimSpace(raw.State))
	if state == "" {
		state = "unknown"
	}
	networks := make([]string, 0, len(raw.NetworkSettings.Networks))
	for key := range raw.NetworkSettings.Networks {
		networks = append(networks, key)
	}
	sort.Strings(networks)
	if raw.Labels == nil {
		raw.Labels = map[string]string{}
	}
	return containerSummary{
		ID: id, ShortID: shortID, Name: name, Created: raw.Created,
		Image: strings.TrimSpace(raw.Image), ImageID: strings.TrimSpace(raw.ImageID), Command: strings.TrimSpace(raw.Command),
		State: state, Status: status, Health: health(status), Networks: networks,
		ComposeProject: label(raw.Labels, "com.docker.compose.project"),
		ComposeService: label(raw.Labels, "com.docker.compose.service"),
		Ports:          ports(raw.Ports), Labels: raw.Labels, MountsCount: len(raw.Mounts),
	}
}

func ports(raw []rawPort) []portMapping {
	type portKey struct {
		private   uint16
		public    uint16
		hasPublic bool
		protocol  string
	}
	seen := make(map[portKey]bool, len(raw))
	output := make([]portMapping, 0, len(raw))
	for _, port := range raw {
		if port.PrivatePort == 0 {
			continue
		}
		protocol := strings.TrimSpace(port.Protocol)
		if protocol == "" {
			protocol = "tcp"
		}
		key := portKey{private: port.PrivatePort, protocol: protocol}
		if port.PublicPort != nil {
			key.public, key.hasPublic = *port.PublicPort, true
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		mapping := portMapping{IP: strings.TrimSpace(port.IP), PrivatePort: port.PrivatePort, PublicPort: port.PublicPort, Protocol: protocol}
		if key.hasPublic && asciiLower(protocol) == "tcp" {
			mapping.URL = fmt.Sprintf("http://localhost:%d", key.public)
		}
		output = append(output, mapping)
	}
	return output
}

func composeStacks(rows []containerSummary) []stackSummary {
	projects := map[string]*stackSummary{}
	for _, row := range rows {
		if row.ComposeProject == nil {
			continue
		}
		project := *row.ComposeProject
		entry := projects[project]
		if entry == nil {
			entry = &stackSummary{
				Project:     project,
				WorkingDir:  label(row.Labels, "com.docker.compose.project.working_dir"),
				ConfigFiles: label(row.Labels, "com.docker.compose.project.config_files"),
			}
			projects[project] = entry
		}
		entry.Total++
		if row.State == "running" {
			entry.Running++
		}
		entry.ContainerIDs = append(entry.ContainerIDs, row.ID)
	}
	result := make([]stackSummary, 0, len(projects))
	for _, entry := range projects {
		result = append(result, *entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Project < result[j].Project })
	return result
}

func label(labels map[string]string, key string) *string {
	value, ok := labels[key]
	if !ok {
		return nil
	}
	return &value
}

func health(status string) string {
	lower := asciiLower(status)
	switch {
	case strings.Contains(lower, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(lower, "(healthy)"):
		return "healthy"
	case strings.Contains(lower, "(health: starting)"):
		return "starting"
	default:
		return ""
	}
}

func asciiLower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}
