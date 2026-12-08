package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type containerStatusResponse struct {
	Available          bool               `json:"available"`
	Error              string             `json:"error,omitempty"`
	ActiveContext      string             `json:"active_context"`
	SocketPath         string             `json:"socket_path"`
	EngineKind         string             `json:"engine_kind"`
	EngineVersion      string             `json:"engine_version,omitempty"`
	APIVersion         string             `json:"api_version,omitempty"`
	OS                 string             `json:"os,omitempty"`
	Arch               string             `json:"arch,omitempty"`
	ContainersRunning  uint64             `json:"containers_running"`
	ContainersPaused   uint64             `json:"containers_paused"`
	ContainersStopped  uint64             `json:"containers_stopped"`
	ImagesCount        uint64             `json:"images_count"`
	MemTotalBytes      *uint64            `json:"mem_total_bytes,omitempty"`
	NCPU               *uint32            `json:"ncpu,omitempty"`
	DockerCLIAvailable bool               `json:"docker_cli_available"`
	DockerCLIPath      string             `json:"docker_cli_path,omitempty"`
	VM                 *containerVMStatus `json:"vm,omitempty"`
}

type containerVMStatus struct {
	State              string   `json:"state"`
	CPUs               *uint32  `json:"cpus,omitempty"`
	MemoryUsedBytes    *uint64  `json:"memory_used_bytes,omitempty"`
	MemoryTargetBytes  *uint64  `json:"memory_target_bytes,omitempty"`
	MemoryCeilingBytes *uint64  `json:"memory_ceiling_bytes,omitempty"`
	CPUPercent         *float64 `json:"cpu_percent,omitempty"`
}

func containerStatusBase(name, socket string, home *string, path string) containerStatusResponse {
	cli := locateContainerCLI(home, path)
	return containerStatusResponse{
		ActiveContext: name, SocketPath: socket, EngineKind: classifyContainerEngine(name, socket, ""),
		DockerCLIPath: cli, DockerCLIAvailable: cli != "",
	}
}

func projectContainerStatus(result containerStatusResponse, info, reportedVersion map[string]any) containerStatusResponse {
	name, socket := result.ActiveContext, result.SocketPath
	result.Available = true
	result.OS = dockerNetworkString(info, "OperatingSystem")
	result.EngineKind = classifyContainerEngine(name, socket, result.OS)
	result.EngineVersion = cmp.Or(dockerNetworkString(reportedVersion, "Version"), dockerNetworkString(info, "ServerVersion"))
	result.APIVersion = dockerNetworkString(reportedVersion, "ApiVersion")
	result.Arch = cmp.Or(dockerNetworkString(info, "Architecture"), dockerNetworkString(reportedVersion, "Arch"))
	result.ContainersRunning = containerStatusCount(info, "ContainersRunning")
	result.ContainersPaused = containerStatusCount(info, "ContainersPaused")
	result.ContainersStopped = containerStatusCount(info, "ContainersStopped")
	result.ImagesCount = containerStatusCount(info, "Images")
	result.MemTotalBytes = containerStatusUint(info, "MemTotal")
	result.NCPU = containerStatusCPUCount(info, "NCPU")
	result.VM = containerStatusVM(info)
	return result
}

func decodeContainerStatusJSON(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func locateContainerCLI(home *string, path string) string {
	var dirs []string
	if home != nil && *home != "" {
		dirs = append(dirs, filepath.Join(*home, ".otto", "bin"))
	}
	dirs = append(dirs, filepath.SplitList(path)...)
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/Applications/Docker.app/Contents/Resources/bin", "/usr/bin")
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		file := filepath.Join(dir, "docker")
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			return file
		}
	}
	return ""
}

func classifyContainerEngine(name, socket, operatingSystem string) string {
	os := containerASCIILower(operatingSystem)
	switch {
	case strings.Contains(os, "kiri"):
		return "kiri"
	case strings.Contains(os, "otto"):
		return "otto"
	case strings.Contains(os, "orbstack"):
		return "orbstack"
	case strings.Contains(os, "docker desktop"):
		return "docker_desktop"
	case strings.Contains(os, "colima"):
		return "colima"
	case strings.Contains(os, "rancher"):
		return "rancher_desktop"
	case strings.Contains(os, "podman"):
		return "podman"
	}
	name = containerASCIILower(name)
	hint := name + " " + containerASCIILower(socket)
	switch {
	case strings.Contains(hint, "/.kiri/") || name == "kiri":
		return "kiri"
	case strings.Contains(hint, "/.otto/") || name == "otto":
		return "otto"
	case strings.Contains(hint, "orbstack"):
		return "orbstack"
	case strings.Contains(hint, "colima"):
		return "colima"
	case strings.Contains(hint, "desktop-linux"), strings.Contains(hint, "docker.app"), strings.Contains(hint, "/.docker/run/docker.sock"):
		return "docker_desktop"
	case strings.Contains(hint, "/.rd/") || strings.Contains(hint, "rancher"):
		return "rancher_desktop"
	case strings.Contains(hint, "podman"):
		return "podman"
	case strings.Contains(hint, "lima"):
		return "lima"
	case name == "custom":
		return "custom"
	default:
		return "unknown"
	}
}

func containerStatusCount(fields map[string]any, key string) uint64 {
	if value := containerStatusUint(fields, key); value != nil {
		return *value
	}
	return 0
}

func containerStatusUint(fields map[string]any, key string) *uint64 {
	number, ok := fields[key].(json.Number)
	if !ok {
		return nil
	}
	value, err := strconv.ParseUint(number.String(), 10, 64)
	if err != nil {
		return nil
	}
	return &value
}

func containerStatusCPUCount(fields map[string]any, key string) *uint32 {
	number := containerStatusUint(fields, key)
	if number == nil || *number > uint64(^uint32(0)) {
		return nil
	}
	value := uint32(*number)
	return &value
}

func containerStatusFloat(fields map[string]any, key string) *float64 {
	number, ok := fields[key].(json.Number)
	if !ok {
		return nil
	}
	value, err := number.Float64()
	if err != nil {
		return nil
	}
	return &value
}

func containerStatusVM(info map[string]any) *containerVMStatus {
	if state := dockerNetworkString(info, "OttoVmState"); state != "" {
		return &containerVMStatus{
			State: state, CPUs: containerStatusCPUCount(info, "OttoVmCpus"),
			MemoryUsedBytes:    containerStatusUint(info, "OttoVmMemoryUsedBytes"),
			MemoryTargetBytes:  containerStatusUint(info, "OttoVmMemoryTargetBytes"),
			MemoryCeilingBytes: containerStatusUint(info, "OttoVmMemoryCeilingBytes"),
			CPUPercent:         containerStatusFloat(info, "OttoVmCpuPercent"),
		}
	}
	_, awakeFact := info["KiriVmAwake"]
	_, versionFact := info["KiriVersion"]
	_, stoppedFact := info["KiriStopped"]
	if !awakeFact && !versionFact && !stoppedFact {
		return nil
	}
	state := "running"
	if stopped, _ := info["KiriStopped"].(bool); stopped {
		state = "stopped"
	} else if awake, ok := info["KiriVmAwake"].(bool); ok && !awake {
		state = "asleep"
	}
	return &containerVMStatus{
		State: state, CPUs: containerStatusCPUCount(info, "NCPU"),
		MemoryUsedBytes:    containerStatusUint(info, "KiriMemoryUsed"),
		MemoryTargetBytes:  containerStatusUint(info, "KiriMemoryTarget"),
		MemoryCeilingBytes: containerStatusUint(info, "KiriMemoryCeiling"),
		CPUPercent:         containerStatusFloat(info, "KiriCpuPercent"),
	}
}

func containerASCIILower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}
