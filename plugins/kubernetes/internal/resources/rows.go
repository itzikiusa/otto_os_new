// Package resources projects field-admitted Kubernetes data into Otto table rows.
package resources

import (
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
)

type Condition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
}

type NodeInput struct {
	Name          string            `json:"name"`
	AgeSeconds    int64             `json:"age_seconds"`
	Labels        map[string]string `json:"labels"`
	Conditions    []Condition       `json:"conditions"`
	Unschedulable bool              `json:"unschedulable"`
	Version       string            `json:"version"`
	CPU           string            `json:"cpu"`
	Memory        string            `json:"memory"`
}

type Metric struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

type NodeRow struct {
	Name           string            `json:"name"`
	Status         string            `json:"status"`
	Roles          string            `json:"roles"`
	Version        string            `json:"version"`
	CPUCapacity    int64             `json:"cpu_capacity"`
	MemoryCapacity int64             `json:"mem_capacity"`
	CPUUsage       *int64            `json:"cpu_usage,omitempty"`
	MemoryUsage    *int64            `json:"mem_usage,omitempty"`
	AgeSeconds     int64             `json:"age_seconds"`
	Labels         map[string]string `json:"labels"`
}

type NamespaceInput struct {
	Name       string `json:"name"`
	Phase      string `json:"phase"`
	AgeSeconds int64  `json:"age_seconds"`
}

type NamespaceRow struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	AgeSeconds int64  `json:"age_seconds"`
}

func Nodes(nodes []NodeInput, metrics []Metric) []NodeRow {
	usage := make(map[string]Metric, len(metrics))
	for _, metric := range metrics {
		usage[metric.Name] = metric
	}
	rows := make([]NodeRow, 0, len(nodes))
	for _, node := range nodes {
		cpu, _ := quantity(node.CPU, cpuFactors)
		memory, _ := quantity(node.Memory, memoryFactors)
		row := NodeRow{
			Name: node.Name, Status: nodeStatus(node), Roles: nodeRoles(node.Labels), Version: node.Version,
			CPUCapacity: cpu, MemoryCapacity: memory, AgeSeconds: node.AgeSeconds, Labels: node.Labels,
		}
		if row.Labels == nil {
			row.Labels = map[string]string{}
		}
		if metric, ok := usage[node.Name]; ok {
			if cpu, ok := quantity(metric.CPU, cpuFactors); ok {
				row.CPUUsage = &cpu
			}
			if memory, ok := quantity(metric.Memory, memoryFactors); ok {
				row.MemoryUsage = &memory
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func nodeStatus(node NodeInput) string {
	status := "NotReady"
	for _, condition := range node.Conditions {
		if condition.Type == "Ready" && condition.Status == "True" {
			status = "Ready"
			break
		}
	}
	if node.Unschedulable {
		return status + ",SchedulingDisabled"
	}
	return status
}

func nodeRoles(labels map[string]string) string {
	const prefix = "node-role.kubernetes.io/"
	roles := make([]string, 0, 2)
	legacy, hasLegacy := labels["kubernetes.io/role"]
	for name := range labels {
		if role, ok := strings.CutPrefix(name, prefix); ok && role != "" {
			roles = append(roles, role)
			if role == legacy {
				hasLegacy = false
			}
		}
	}
	if hasLegacy {
		roles = append(roles, legacy)
	}
	if len(roles) == 0 {
		return "<none>"
	}
	sort.Strings(roles)
	return strings.Join(roles, ",")
}

func Namespaces(namespaces []NamespaceInput) []NamespaceRow {
	rows := make([]NamespaceRow, len(namespaces))
	for i, ns := range namespaces {
		rows[i] = NamespaceRow{Name: ns.Name, Status: ns.Phase, AgeSeconds: ns.AgeSeconds}
	}
	return rows
}

type factor struct {
	multiply, divide float64
}

var cpuFactors = map[string]factor{
	"": {multiply: 1000}, "m": {multiply: 1}, "u": {divide: 1000}, "n": {divide: 1e6}, "k": {multiply: 1e6},
}

var memoryFactors = map[string]factor{
	"": {multiply: 1}, "Ki": {multiply: 1 << 10}, "Mi": {multiply: 1 << 20}, "Gi": {multiply: 1 << 30},
	"Ti": {multiply: 1 << 40}, "Pi": {multiply: 1 << 50}, "Ei": {multiply: 1 << 60},
	"k": {multiply: 1e3}, "M": {multiply: 1e6}, "G": {multiply: 1e9}, "T": {multiply: 1e12},
	"P": {multiply: 1e15}, "E": {multiply: 1e18}, "m": {multiply: 1e-3},
}

func quantity(raw string, factors map[string]factor) (int64, bool) {
	value := strings.TrimSpace(raw)
	number, unit := splitQuantity(value)
	factor, ok := factors[unit]
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(number, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	if factor.divide == 0 {
		parsed *= factor.multiply
	} else {
		parsed /= factor.divide
	}
	switch rounded := math.Round(parsed); {
	case rounded >= math.MaxInt64:
		return math.MaxInt64, true
	case rounded <= math.MinInt64:
		return math.MinInt64, true
	default:
		return int64(rounded), true
	}
}

func splitQuantity(value string) (string, string) {
	for i := 0; i < len(value); i++ {
		char := value[i]
		switch {
		case char >= '0' && char <= '9', char == '.', char == '+', char == '-':
			continue
		case (char == 'e' || char == 'E') && i+1 < len(value):
			// Kubernetes decimal exponents have no separate unit suffix.
			if strings.IndexFunc(value[i+1:], func(r rune) bool {
				return (r < '0' || r > '9') && r != '+' && r != '-'
			}) == -1 {
				continue
			}
		}
		return value[:i], value[i:]
	}
	return value, ""
}
