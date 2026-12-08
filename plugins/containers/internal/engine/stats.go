package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

type statsResponse struct {
	ContainerID      string  `json:"container_id"`
	ReadAt           string  `json:"read_at"`
	CPUPercent       float64 `json:"cpu_percent"`
	MemoryUsageBytes uint64  `json:"memory_usage_bytes"`
	MemoryLimitBytes uint64  `json:"memory_limit_bytes"`
	MemoryPercent    float64 `json:"memory_percent"`
	NetRXBytes       uint64  `json:"net_rx_bytes"`
	NetTXBytes       uint64  `json:"net_tx_bytes"`
	BlockReadBytes   uint64  `json:"block_read_bytes"`
	BlockWriteBytes  uint64  `json:"block_write_bytes"`
	PIDs             uint64  `json:"pids"`
}

func parseStats(id string, raw []byte) (statsResponse, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data any
	if err := decoder.Decode(&data); err != nil {
		return statsResponse{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return statsResponse{}, errors.New("unexpected data after Docker stats")
	}
	value := func(path ...string) any {
		v, _ := at(data, path...)
		return v
	}
	number := func(path ...string) uint64 { return uintValue(value(path...)) }
	readAt, _ := value("read").(string)
	output := statsResponse{
		ContainerID: id,
		ReadAt:      strings.TrimSpace(readAt),
		PIDs:        number("pids_stats", "current"),
	}
	cpu := difference(number("cpu_stats", "cpu_usage", "total_usage"), number("precpu_stats", "cpu_usage", "total_usage"))
	system := difference(number("cpu_stats", "system_cpu_usage"), number("precpu_stats", "system_cpu_usage"))
	online, ok := uintNumber(value("cpu_stats", "online_cpus"))
	if !ok {
		perCPU, _ := value("cpu_stats", "cpu_usage", "percpu_usage").([]any)
		online = uint64(len(perCPU))
	}
	if cpu > 0 && system > 0 {
		output.CPUPercent = math.Round((float64(cpu)/float64(system))*float64(max(1, online))*100*100) / 100
	}
	cache, present := at(data, "memory_stats", "stats", "inactive_file")
	if !present {
		cache = value("memory_stats", "stats", "cache")
	}
	output.MemoryUsageBytes = difference(number("memory_stats", "usage"), uintValue(cache))
	output.MemoryLimitBytes = number("memory_stats", "limit")
	if output.MemoryLimitBytes > 0 {
		output.MemoryPercent = math.Round((float64(output.MemoryUsageBytes)/float64(output.MemoryLimitBytes))*100*100) / 100
	}
	interfaces, _ := value("networks").(map[string]any)
	for _, entry := range interfaces {
		row, _ := entry.(map[string]any)
		output.NetRXBytes = saturatingAdd(output.NetRXBytes, uintValue(row["rx_bytes"]))
		output.NetTXBytes = saturatingAdd(output.NetTXBytes, uintValue(row["tx_bytes"]))
	}
	devices, _ := value("blkio_stats", "io_service_bytes_recursive").([]any)
	for _, entry := range devices {
		row, _ := entry.(map[string]any)
		kind, _ := row["op"].(string)
		amount := uintValue(row["value"])
		switch asciiLower(strings.TrimSpace(kind)) {
		case "read":
			output.BlockReadBytes = saturatingAdd(output.BlockReadBytes, amount)
		case "write":
			output.BlockWriteBytes = saturatingAdd(output.BlockWriteBytes, amount)
		}
	}
	return output, nil
}

func at(value any, path ...string) (any, bool) {
	for _, key := range path {
		row, _ := value.(map[string]any)
		var ok bool
		if value, ok = row[key]; !ok {
			return nil, false
		}
	}
	return value, true
}

func uintNumber(value any) (uint64, bool) {
	raw, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	value64, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	return value64, true
}

func uintValue(value any) uint64 {
	number, _ := uintNumber(value)
	return number
}

func difference(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

func saturatingAdd(a, b uint64) uint64 {
	if b > math.MaxUint64-a {
		return math.MaxUint64
	}
	return a + b
}
