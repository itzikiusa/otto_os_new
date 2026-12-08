package sqlast

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
)

const MaxChunkBytes uint32 = 64 * 1024

// WriteChunks bounds each frame, not the complete source-owned document.
func WriteChunks(writer io.Writer, reader io.Reader, limit uint32) error {
	if limit == 0 || limit > MaxChunkBytes {
		return ErrProtocol
	}
	buffer := make([]byte, int(limit))
	for {
		n, err := reader.Read(buffer)
		if n < 0 || n > len(buffer) {
			return ErrProtocol
		}
		if n > 0 {
			if e := WriteFrame(writer, buffer[:n], limit); e != nil {
				return e
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return writeAll(writer, []byte{0, 0, 0, 0})
}

type chunkReader struct {
	source    io.Reader
	limit     uint32
	remaining uint32
	ended     bool
}

func NewChunkReader(source io.Reader, limit uint32) io.Reader {
	return &chunkReader{source: source, limit: limit}
}
func (reader *chunkReader) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	if reader.limit == 0 || reader.limit > MaxChunkBytes {
		return 0, ErrProtocol
	}
	if reader.ended {
		return 0, io.EOF
	}
	if reader.remaining == 0 {
		var header [4]byte
		if _, err := io.ReadFull(reader.source, header[:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		reader.remaining = binary.BigEndian.Uint32(header[:])
		if reader.remaining > reader.limit {
			return 0, ErrFrameTooLarge
		}
		if reader.remaining == 0 {
			reader.ended = true
			return 0, io.EOF
		}
	}
	if uint64(len(buffer)) > uint64(reader.remaining) {
		buffer = buffer[:reader.remaining]
	}
	n, err := reader.source.Read(buffer)
	reader.remaining -= uint32(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}
func writeResponse(writer io.Writer, response Response) error {
	status := "result"
	body := response.Result
	if response.Error != nil {
		status = "error"
		var err error
		body, err = json.Marshal(response.Error)
		if err != nil {
			return err
		}
	}
	header, err := json.Marshal(map[string]any{"protocol": ProtocolVersion, "id": response.ID, "status": status})
	if err != nil {
		return err
	}
	if err = WriteFrame(writer, header, MaxChunkBytes); err != nil {
		return err
	}
	return WriteChunks(writer, bytes.NewReader(body), MaxChunkBytes)
}
func readResponse(reader io.Reader, id uint64) (Response, error) {
	raw, err := ReadFrame(reader, MaxChunkBytes)
	if err != nil {
		return Response{}, err
	}
	fields, err := object(raw, "protocol", "id", "status")
	if err != nil || len(fields) != 3 {
		return Response{}, ErrProtocol
	}
	var header struct {
		Protocol uint32 `json:"protocol"`
		ID       uint64 `json:"id"`
		Status   string `json:"status"`
	}
	if json.Unmarshal(raw, &header) != nil || header.Protocol != ProtocolVersion || header.ID != id || header.Status != "result" && header.Status != "error" {
		return Response{}, ErrProtocol
	}
	body, err := io.ReadAll(NewChunkReader(reader, MaxChunkBytes))
	if err != nil {
		return Response{}, err
	}
	response := Response{Protocol: ProtocolVersion, ID: id}
	if header.Status == "error" {
		failure, err := decodeWorkerError(body)
		if err != nil {
			return Response{}, err
		}
		response.Error = failure
	} else {
		if !validWireJSON(body) || bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
			return Response{}, ErrProtocol
		}
		response.Result = body
	}
	return response, nil
}
