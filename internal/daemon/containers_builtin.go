//go:build !otto_containers_installed_only

package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/rustutf8"
)

const containerNetworksPath = "/v1.47/networks"

const containersInstalledOnly = false

func readBuiltinContainerNetworks(ctx context.Context, socket string) (containerNetworksResponse, error) {
	body, truncated, err := readDockerInventory(ctx, socket, containerNetworksPath)
	if err != nil {
		return containerNetworksResponse{}, err
	}
	if truncated {
		return containerNetworksResponse{}, core.Error{Kind: core.PayloadTooLarge, Detail: "Docker JSON response from /v1.47/networks exceeded 16 MiB safety limit"}
	}
	rows := decodeContainerNetworks(body)
	if rows == nil {
		return containerNetworksResponse{}, core.Error{Kind: core.Upstream, Detail: "parse Docker JSON from /v1.47/networks: expected a JSON array"}
	}
	return projectContainerNetworks(rows), nil
}

func readDockerInventory(ctx context.Context, socket, path string) ([]byte, bool, error) {
	response, err := openDockerInventory(ctx, socket, path)
	if err != nil {
		return nil, false, err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, containerReadLimit+1))
	if err != nil {
		return nil, false, core.Error{Kind: core.Upstream, Detail: "read Docker response: " + err.Error()}
	}
	if len(body) > containerReadLimit {
		return body[:containerReadLimit], true, nil
	}
	return body, false, nil
}

func openDockerInventory(ctx context.Context, socket, path string) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "Docker inventory: " + err.Error()}
	}
	var dialer net.Dialer
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 * 1024,
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "")
	request.Header.Set("X-Otto-Background", "1")
	request.Header.Set("X-Kiri-Background", "1")
	response, err := client.Do(request)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "Docker inventory: " + err.Error()}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		const maxErrorBody = 64 * 1024
		body, err := io.ReadAll(io.LimitReader(response.Body, maxErrorBody))
		if err != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: "read Docker error: " + err.Error()}
		}
		return nil, dockerInventoryError(response.StatusCode, body)
	}
	return response, nil
}

func dockerInventoryError(status int, body []byte) error {
	var doc map[string]any
	var message string
	if json.Unmarshal(body, &doc) == nil {
		message = dockerNetworkString(doc, "message")
	}
	if message == "" {
		message = takeNetworkRunes(strings.TrimSpace(strings.ToValidUTF8(string(body), "�")), 400)
	}
	if message == "" {
		message = fmt.Sprintf("Docker daemon returned HTTP %d", status)
	}
	kind := core.Upstream
	switch status {
	case http.StatusBadRequest:
		kind = core.Invalid
	case http.StatusNotFound:
		kind = core.NotFound
	case http.StatusConflict:
		kind = core.Conflict
	}
	return core.Error{Kind: kind, Detail: message}
}

func readBuiltinContainerList(ctx context.Context, socket string, all bool) (containerListResponse, error) {
	path := "/v1.47/containers/json?all=" + strconv.FormatBool(all)
	body, truncated, err := readDockerInventory(ctx, socket, path)
	if err != nil {
		return containerListResponse{}, err
	}
	return parseContainerList(body, truncated)
}

type rawContainerListPort struct {
	IP          string  `json:"IP"`
	PrivatePort uint16  `json:"PrivatePort"`
	PublicPort  *uint16 `json:"PublicPort"`
	Protocol    string  `json:"Type"`
}

type rawContainerListRow struct {
	ID              string                 `json:"Id"`
	Names           []string               `json:"Names"`
	Image           string                 `json:"Image"`
	ImageID         string                 `json:"ImageID"`
	Command         string                 `json:"Command"`
	Created         int64                  `json:"Created"`
	State           string                 `json:"State"`
	Status          string                 `json:"Status"`
	Labels          map[string]string      `json:"Labels"`
	Ports           []rawContainerListPort `json:"Ports"`
	Mounts          []json.RawMessage      `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]json.RawMessage `json:"Networks"`
	} `json:"NetworkSettings"`
}

func parseContainerList(body []byte, truncated bool) (containerListResponse, error) {
	var rows []containerListRow
	if truncated {
		var err error
		rows, err = leadingContainerListRows(body)
		if err != nil {
			return containerListResponse{}, err
		}
	} else {
		var input []json.RawMessage
		if err := json.Unmarshal(body, &input); err != nil {
			return containerListResponse{}, core.Error{Kind: core.Upstream, Detail: "parse Docker container list: " + err.Error()}
		}
		if input == nil {
			return containerListResponse{}, core.Error{Kind: core.Upstream, Detail: "parse Docker container list: expected Docker container array"}
		}
		rows = make([]containerListRow, 0, len(input))
		for _, item := range input {
			row, err := decodeContainerListRow(item)
			if err != nil {
				return containerListResponse{}, core.Error{Kind: core.Upstream, Detail: "parse Docker container list: " + err.Error()}
			}
			rows = append(rows, row)
		}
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
	return containerListResponse{Containers: rows, Stacks: containerListStacks(rows), Truncated: truncated}, nil
}

// The native read preserves complete leading rows from an oversized array.
// RC.19 declines the body before decoding a partial result.
func leadingContainerListRows(body []byte) ([]containerListRow, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "Docker container inventory exceeded 16 MiB safety limit"}
	}
	var rows []containerListRow
	for decoder.More() {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			break
		}
		row, err := decodeContainerListRow(raw)
		if err != nil {
			break
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "Docker container inventory exceeded 16 MiB safety limit before a complete entry could be decoded"}
	}
	return rows, nil
}

func decodeContainerListRow(raw json.RawMessage) (containerListRow, error) {
	var row *rawContainerListRow
	if !utf8.Valid(raw) {
		return containerListRow{}, errors.New("invalid UTF-8 Docker container entry")
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		return containerListRow{}, err
	}
	if row == nil {
		return containerListRow{}, errors.New("invalid empty Docker container entry")
	}
	return summarizeContainerListRow(*row), nil
}

func summarizeContainerListRow(raw rawContainerListRow) containerListRow {
	id := strings.TrimSpace(raw.ID)
	shortID := shortNetworkID(id)
	name := shortID
	if len(raw.Names) > 0 {
		if display := strings.TrimLeft(strings.TrimSpace(raw.Names[0]), "/"); display != "" {
			name = display
		}
	}
	status, state := strings.TrimSpace(raw.Status), containerASCIILower(strings.TrimSpace(raw.State))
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
	return containerListRow{
		ID: id, ShortID: shortID, Name: name, Created: raw.Created,
		Image: strings.TrimSpace(raw.Image), ImageID: strings.TrimSpace(raw.ImageID), Command: strings.TrimSpace(raw.Command),
		State: state, Status: status, Health: containerListHealth(status), Networks: networks,
		ComposeProject: containerListLabel(raw.Labels, "com.docker.compose.project"),
		ComposeService: containerListLabel(raw.Labels, "com.docker.compose.service"),
		Ports:          containerListPorts(raw.Ports), Labels: raw.Labels, MountsCount: len(raw.Mounts),
	}
}

func containerListPorts(raw []rawContainerListPort) []containerListPort {
	type portKey struct {
		private   uint16
		public    uint16
		hasPublic bool
		protocol  string
	}
	seen := make(map[portKey]bool, len(raw))
	output := make([]containerListPort, 0, len(raw))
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
		mapping := containerListPort{IP: strings.TrimSpace(port.IP), PrivatePort: port.PrivatePort, PublicPort: port.PublicPort, Protocol: protocol}
		if key.hasPublic && containerASCIILower(protocol) == "tcp" {
			mapping.URL = fmt.Sprintf("http://localhost:%d", key.public)
		}
		output = append(output, mapping)
	}
	return output
}

func containerListStacks(rows []containerListRow) []containerListStack {
	projects := map[string]*containerListStack{}
	for _, row := range rows {
		if row.ComposeProject == nil {
			continue
		}
		project := *row.ComposeProject
		entry := projects[project]
		if entry == nil {
			entry = &containerListStack{
				Project:     project,
				WorkingDir:  containerListLabel(row.Labels, "com.docker.compose.project.working_dir"),
				ConfigFiles: containerListLabel(row.Labels, "com.docker.compose.project.config_files"),
			}
			projects[project] = entry
		}
		entry.Total++
		if row.State == "running" {
			entry.Running++
		}
		entry.ContainerIDs = append(entry.ContainerIDs, row.ID)
	}
	result := make([]containerListStack, 0, len(projects))
	for _, entry := range projects {
		result = append(result, *entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Project < result[j].Project })
	return result
}

func containerListLabel(labels map[string]string, key string) *string {
	value, ok := labels[key]
	if !ok {
		return nil
	}
	return &value
}

func containerListHealth(status string) string {
	lower := containerASCIILower(status)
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

func readBuiltinContainerStats(ctx context.Context, socket, id string) (containerStatsResponse, error) {
	segment := strings.ReplaceAll(url.PathEscape(id), ":", "%3A")
	path := "/v1.47/containers/" + segment + "/stats?stream=false"
	body, truncated, err := readDockerInventory(ctx, socket, path)
	if err != nil {
		return containerStatsResponse{}, err
	}
	if truncated {
		return containerStatsResponse{}, core.Error{Kind: core.PayloadTooLarge, Detail: "Docker JSON response from " + path + " exceeded 16 MiB safety limit"}
	}
	stats, err := parseContainerStats(id, body)
	if err != nil {
		return containerStatsResponse{}, core.Error{Kind: core.Upstream, Detail: "parse Docker JSON from " + path + ": " + err.Error()}
	}
	return stats, nil
}

func parseContainerStats(id string, raw []byte) (containerStatsResponse, error) {
	if !utf8.Valid(raw) {
		return containerStatsResponse{}, errors.New("invalid UTF-8 Docker stats")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data any
	if err := decoder.Decode(&data); err != nil {
		return containerStatsResponse{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return containerStatsResponse{}, errors.New("unexpected data after Docker stats")
	}
	value := func(path ...string) any {
		v, _ := dockerStatsLookup(data, path...)
		return v
	}
	number := func(path ...string) uint64 { return dockerStatsUint(value(path...)) }
	readAt, _ := value("read").(string)
	output := containerStatsResponse{
		ContainerID: id,
		ReadAt:      strings.TrimSpace(readAt),
		PIDs:        number("pids_stats", "current"),
	}
	cpu := dockerStatsDifference(number("cpu_stats", "cpu_usage", "total_usage"), number("precpu_stats", "cpu_usage", "total_usage"))
	system := dockerStatsDifference(number("cpu_stats", "system_cpu_usage"), number("precpu_stats", "system_cpu_usage"))
	online, ok := dockerStatsNumber(value("cpu_stats", "online_cpus"))
	if !ok {
		perCPU, _ := value("cpu_stats", "cpu_usage", "percpu_usage").([]any)
		online = uint64(len(perCPU))
	}
	if cpu > 0 && system > 0 {
		output.CPUPercent = containerStatsFloat(math.Round((float64(cpu)/float64(system))*float64(max(1, online))*100*100) / 100)
	}
	cache, present := dockerStatsLookup(data, "memory_stats", "stats", "inactive_file")
	if !present {
		cache = value("memory_stats", "stats", "cache")
	}
	output.MemoryUsageBytes = dockerStatsDifference(number("memory_stats", "usage"), dockerStatsUint(cache))
	output.MemoryLimitBytes = number("memory_stats", "limit")
	if output.MemoryLimitBytes > 0 {
		output.MemoryPercent = containerStatsFloat(math.Round((float64(output.MemoryUsageBytes)/float64(output.MemoryLimitBytes))*100*100) / 100)
	}
	interfaces, _ := value("networks").(map[string]any)
	for _, entry := range interfaces {
		row, _ := entry.(map[string]any)
		output.NetRXBytes = dockerStatsAdd(output.NetRXBytes, dockerStatsUint(row["rx_bytes"]))
		output.NetTXBytes = dockerStatsAdd(output.NetTXBytes, dockerStatsUint(row["tx_bytes"]))
	}
	devices, _ := value("blkio_stats", "io_service_bytes_recursive").([]any)
	for _, entry := range devices {
		row, _ := entry.(map[string]any)
		kind, _ := row["op"].(string)
		amount := dockerStatsUint(row["value"])
		switch containerASCIILower(strings.TrimSpace(kind)) {
		case "read":
			output.BlockReadBytes = dockerStatsAdd(output.BlockReadBytes, amount)
		case "write":
			output.BlockWriteBytes = dockerStatsAdd(output.BlockWriteBytes, amount)
		}
	}
	return output, nil
}

func dockerStatsLookup(value any, path ...string) (any, bool) {
	for _, key := range path {
		row, _ := value.(map[string]any)
		var ok bool
		if value, ok = row[key]; !ok {
			return nil, false
		}
	}
	return value, true
}

func dockerStatsNumber(value any) (uint64, bool) {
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

func dockerStatsUint(value any) uint64 {
	number, _ := dockerStatsNumber(value)
	return number
}

func dockerStatsDifference(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

func dockerStatsAdd(a, b uint64) uint64 {
	if b > math.MaxUint64-a {
		return math.MaxUint64
	}
	return a + b
}

func readBuiltinContainerLogs(ctx context.Context, input containerReadInput) (containerLogsResponse, error) {
	segment := strings.ReplaceAll(url.PathEscape(input.ID), ":", "%3A")
	response, err := openDockerInventory(ctx, input.Socket, containerLogPath(segment, input))
	if err != nil {
		return containerLogsResponse{}, err
	}
	defer response.Body.Close()
	logs, err := readContainerLogs(input, response.Body, containerLogScanLimit)
	if err != nil {
		return containerLogsResponse{}, core.Error{Kind: core.Upstream, Detail: "read Docker response stream: " + err.Error()}
	}
	return logs, nil
}

const (
	containerLogScanLimit     = 64 * 1024 * 1024
	containerLogRetainedLimit = 4 * 1024 * 1024
	containerLogLineLimit     = 64 * 1024
)

func (l containerLogLine) size() int { return len(l.Stream) + len(l.Timestamp) + len(l.Text) }

func containerLogTail(req containerReadInput) int {
	if req.Tail == nil {
		return 200
	}
	return int(min(5000, max(1, *req.Tail)))
}

func containerLogPath(id string, req containerReadInput) string {
	tail := containerLogTail(req)
	if req.Since != nil {
		tail++
	}
	path := fmt.Sprintf("/v1.47/containers/%s/logs?stdout=true&stderr=true&tail=%d&timestamps=%t", id, tail, req.Timestamps)
	if req.Since != nil {
		path += "&since=" + strconv.FormatInt(*req.Since, 10)
	}
	return path
}

type containerLogLineBuffer struct {
	data    []byte
	clamped bool
}

func (a *containerLogLineBuffer) append(piece []byte) {
	remaining := containerLogLineLimit - len(a.data)
	if len(piece) > remaining {
		a.clamped = true
		piece = piece[:remaining]
	}
	a.data = append(a.data, piece...)
}

type containerLogCollector struct {
	timestamps         bool
	detected           bool
	mux                bool
	header             [8]byte
	headerLen          int
	remaining          uint32
	stream             int
	accumulators       [3]containerLogLineBuffer
	lines              []containerLogLine
	head, count, bytes int
	evicted            bool
}

var containerMuxStreams = [...]string{"stdout", "stderr", "stdin"}

func readContainerLogs(req containerReadInput, reader io.Reader, limit int64) (containerLogsResponse, error) {
	collector := containerLogCollector{timestamps: req.Timestamps, lines: make([]containerLogLine, containerLogTail(req))}
	limited := &io.LimitedReader{R: reader, N: limit}
	buffer := make([]byte, 32*1024)
	for {
		n, err := limited.Read(buffer)
		collector.push(buffer[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return containerLogsResponse{}, err
		}
	}
	eof := true
	if limited.N == 0 {
		// At the byte boundary, read one byte to distinguish exact EOF from a cut.
		_, err := io.ReadFull(reader, buffer[:1])
		if err != nil && err != io.EOF {
			return containerLogsResponse{}, err
		}
		eof = err == io.EOF
	}
	return collector.finish(req.ID, eof), nil
}

func (c *containerLogCollector) push(chunk []byte) {
	if !c.detected {
		n := copy(c.header[c.headerLen:], chunk)
		c.headerLen += n
		if c.headerLen < len(c.header) {
			return
		}
		chunk = chunk[n:]
		c.detected = true
		c.mux = c.header[0] <= 2 && c.header[1] == 0 && c.header[2] == 0 && c.header[3] == 0
		if !c.mux {
			c.feed("tty", &c.accumulators[0], c.header[:])
		} else {
			c.startFrame()
		}
	}
	if !c.mux {
		c.feed("tty", &c.accumulators[0], chunk)
		return
	}
	for len(chunk) > 0 {
		if c.remaining == 0 {
			n := copy(c.header[c.headerLen:], chunk)
			c.headerLen += n
			chunk = chunk[n:]
			if c.headerLen == len(c.header) {
				c.startFrame()
			}
			continue
		}
		n := int(min(uint64(c.remaining), uint64(len(chunk))))
		c.feed(containerMuxStreams[c.stream], &c.accumulators[c.stream], chunk[:n])
		c.remaining -= uint32(n)
		chunk = chunk[n:]
	}
}

func (c *containerLogCollector) startFrame() {
	c.stream = 2
	if c.header[0] == 1 || c.header[0] == 2 {
		c.stream = int(c.header[0]) - 1
	}
	c.remaining = binary.BigEndian.Uint32(c.header[4:])
	c.headerLen = 0
}

func (c *containerLogCollector) feed(stream string, acc *containerLogLineBuffer, chunk []byte) {
	for {
		end := bytes.IndexByte(chunk, '\n')
		if end < 0 {
			acc.append(chunk)
			return
		}
		acc.append(chunk[:end])
		c.line(stream, acc)
		acc.data = acc.data[:0]
		acc.clamped = false
		chunk = chunk[end+1:]
	}
}

func (c *containerLogCollector) line(stream string, acc *containerLogLineBuffer) {
	line := containerLogLine{Stream: stream, Text: rustutf8.Lossy(bytes.TrimSuffix(acc.data, []byte{'\r'}))}
	if acc.clamped {
		line.Text += "… [truncated]"
		c.evicted = true
	}
	if c.timestamps {
		ts, rest, ok := strings.Cut(line.Text, " ")
		if ok && len(ts) >= 20 && strings.Contains(ts, "T") {
			line.Timestamp, line.Text = ts, rest
		}
	}
	for c.count > 0 && (c.count >= len(c.lines) || c.bytes+line.size() > containerLogRetainedLimit) {
		c.bytes -= c.lines[c.head].size()
		c.lines[c.head] = containerLogLine{}
		c.head = (c.head + 1) % len(c.lines)
		c.count--
		c.evicted = true
	}
	c.lines[(c.head+c.count)%len(c.lines)] = line
	c.count++
	c.bytes += line.size()
}

func (c *containerLogCollector) finish(id string, eof bool) containerLogsResponse {
	if !c.detected {
		c.feed("tty", &c.accumulators[0], c.header[:c.headerLen])
	}
	if eof {
		for index := range c.accumulators {
			acc := &c.accumulators[index]
			if len(acc.data) > 0 {
				stream := "tty"
				if c.mux {
					stream = containerMuxStreams[index]
				}
				c.line(stream, acc)
			}
		}
	}
	result := containerLogsResponse{ContainerID: id, Lines: make([]containerLogLine, c.count), Truncated: c.evicted || !eof, BoundaryUnknown: !eof}
	for index := range result.Lines {
		result.Lines[index] = c.lines[(c.head+index)%len(c.lines)]
	}
	if eof {
		for index := len(result.Lines) - 1; index >= 0; index-- {
			if next, ok := containerLogTimestamp(result.Lines[index].Timestamp); ok {
				result.NextSince = &next
				break
			}
		}
	}
	return result
}

func containerLogTimestamp(value string) (int64, bool) {
	if len(value) < 20 || value[4] != '-' || value[7] != '-' || (value[10] != 'T' && value[10] != 't') || value[13] != ':' || value[16] != ':' {
		return 0, false
	}
	year, y := strconv.Atoi(value[:4])
	month, m := strconv.Atoi(value[5:7])
	day, d := strconv.Atoi(value[8:10])
	hour, h := strconv.Atoi(value[11:13])
	minute, n := strconv.Atoi(value[14:16])
	second, s := strconv.Atoi(value[17:19])
	if y != nil || m != nil || d != nil || h != nil || n != nil || s != nil || month < 1 || month > 12 ||
		day < 1 || day > 31 || hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 60 {
		return 0, false
	}
	zone := value[19:]
	if strings.HasPrefix(zone, ".") {
		zone = strings.TrimLeft(zone[1:], "0123456789")
	}
	offset := 0
	if zone != "Z" && zone != "z" {
		if len(zone) != 6 || zone[3] != ':' || zone[0] != '+' && zone[0] != '-' {
			return 0, false
		}
		hours, errHours := strconv.Atoi(zone[1:3])
		minutes, errMinutes := strconv.Atoi(zone[4:6])
		if errHours != nil || errMinutes != nil || hours > 23 || minutes > 59 {
			return 0, false
		}
		offset = (hours*60 + minutes) * 60
		if zone[0] == '-' {
			offset = -offset
		}
	}
	seconds := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC).Unix() - int64(offset)
	return seconds, seconds >= 0
}
