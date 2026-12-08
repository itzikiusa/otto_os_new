package engine

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	maxLogScan   = 64 * 1024 * 1024
	maxLogBytes  = 4 * 1024 * 1024
	maxLineBytes = 64 * 1024
)

type logLine struct {
	Stream    string `json:"stream"`
	Timestamp string `json:"timestamp,omitempty"`
	Text      string `json:"text"`
}

func (l logLine) size() int { return len(l.Stream) + len(l.Timestamp) + len(l.Text) }

type logsResponse struct {
	ContainerID     string    `json:"container_id"`
	Lines           []logLine `json:"lines"`
	Truncated       bool      `json:"truncated"`
	NextSince       *int64    `json:"next_since,omitempty"`
	BoundaryUnknown bool      `json:"boundary_unknown"`
}

func logTail(req request) int {
	if req.Tail == nil {
		return 200
	}
	return int(min(5000, max(1, *req.Tail)))
}

func logPath(id string, req request) string {
	tail := logTail(req)
	if req.Since != nil {
		tail++
	}
	path := fmt.Sprintf("%s/containers/%s/logs?stdout=true&stderr=true&tail=%d&timestamps=%t", apiPrefix, id, tail, req.Timestamps)
	if req.Since != nil {
		path += "&since=" + strconv.FormatInt(*req.Since, 10)
	}
	return path
}

type lineAccumulator struct {
	data    []byte
	clamped bool
}

func (a *lineAccumulator) append(piece []byte) {
	remaining := maxLineBytes - len(a.data)
	if len(piece) > remaining {
		a.clamped = true
		piece = piece[:remaining]
	}
	a.data = append(a.data, piece...)
}

type logCollector struct {
	timestamps         bool
	detected           bool
	mux                bool
	header             [8]byte
	headerLen          int
	remaining          uint32
	stream             int
	accumulators       [3]lineAccumulator
	lines              []logLine
	head, count, bytes int
	evicted            bool
}

var muxStreams = [...]string{"stdout", "stderr", "stdin"}

func readLogs(req request, reader io.Reader, limit int64) (logsResponse, error) {
	collector := logCollector{timestamps: req.Timestamps, lines: make([]logLine, logTail(req))}
	limited := &io.LimitedReader{R: reader, N: limit}
	buffer := make([]byte, 32*1024)
	for {
		n, err := limited.Read(buffer)
		collector.push(buffer[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return logsResponse{}, err
		}
	}
	eof := true
	if limited.N == 0 {
		// At the byte boundary, read one byte to distinguish exact EOF from a cut.
		_, err := io.ReadFull(reader, buffer[:1])
		if err != nil && err != io.EOF {
			return logsResponse{}, err
		}
		eof = err == io.EOF
	}
	return collector.finish(req.ID, eof), nil
}

func (c *logCollector) push(chunk []byte) {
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
		c.feed(muxStreams[c.stream], &c.accumulators[c.stream], chunk[:n])
		c.remaining -= uint32(n)
		chunk = chunk[n:]
	}
}

func (c *logCollector) startFrame() {
	c.stream = 2
	if c.header[0] == 1 || c.header[0] == 2 {
		c.stream = int(c.header[0]) - 1
	}
	c.remaining = binary.BigEndian.Uint32(c.header[4:])
	c.headerLen = 0
}

func (c *logCollector) feed(stream string, acc *lineAccumulator, chunk []byte) {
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

func (c *logCollector) line(stream string, acc *lineAccumulator) {
	line := logLine{Stream: stream, Text: lossyUTF8(bytes.TrimSuffix(acc.data, []byte{'\r'}))}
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
	for c.count > 0 && (c.count >= len(c.lines) || c.bytes+line.size() > maxLogBytes) {
		c.bytes -= c.lines[c.head].size()
		c.lines[c.head] = logLine{}
		c.head = (c.head + 1) % len(c.lines)
		c.count--
		c.evicted = true
	}
	c.lines[(c.head+c.count)%len(c.lines)] = line
	c.count++
	c.bytes += line.size()
}

func (c *logCollector) finish(id string, eof bool) logsResponse {
	if !c.detected {
		c.feed("tty", &c.accumulators[0], c.header[:c.headerLen])
	}
	if eof {
		for index := range c.accumulators {
			acc := &c.accumulators[index]
			if len(acc.data) > 0 {
				stream := "tty"
				if c.mux {
					stream = muxStreams[index]
				}
				c.line(stream, acc)
			}
		}
	}
	result := logsResponse{ContainerID: id, Lines: make([]logLine, c.count), Truncated: c.evicted || !eof, BoundaryUnknown: !eof}
	for index := range result.Lines {
		result.Lines[index] = c.lines[(c.head+index)%len(c.lines)]
	}
	if eof {
		for index := len(result.Lines) - 1; index >= 0; index-- {
			if next, ok := timestampSeconds(result.Lines[index].Timestamp); ok {
				result.NextSince = &next
				break
			}
		}
	}
	return result
}

func timestampSeconds(value string) (int64, bool) {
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
