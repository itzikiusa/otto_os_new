package jupyter

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

const delimiter = "<IDS|MSG>"

type Channel string

const (
	Shell     Channel = "shell"
	IOPub     Channel = "iopub"
	Stdin     Channel = "stdin"
	Control   Channel = "control"
	Heartbeat Channel = "hb"
)

type header struct {
	MessageID string     `json:"msg_id"`
	Username  string     `json:"username"`
	Session   string     `json:"session"`
	Date      *time.Time `json:"date,omitempty"`
	Type      string     `json:"msg_type"`
	Version   string     `json:"version"`
}

type message struct {
	header  header
	parent  *header
	content json.RawMessage
}

func decodeHeader(data []byte) (header, bool) {
	var fields struct {
		MessageID *string    `json:"msg_id"`
		Username  *string    `json:"username"`
		Session   *string    `json:"session"`
		Date      *time.Time `json:"date"`
		Type      *string    `json:"msg_type"`
		Version   *string    `json:"version"`
	}
	if json.Unmarshal(data, &fields) != nil || fields.MessageID == nil || fields.Username == nil ||
		fields.Session == nil || fields.Type == nil || fields.Version == nil {
		return header{}, false
	}
	date := fields.Date
	if date == nil {
		epoch := time.Unix(0, 0).UTC()
		date = &epoch
	}
	return header{*fields.MessageID, *fields.Username, *fields.Session, date, *fields.Type, *fields.Version}, true
}

// The connection file's hex string is itself the MAC key. Do not hex-decode the key.
func signature(key string, parts [][]byte) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	for _, part := range parts {
		_, _ = mac.Write(part)
	}
	return mac.Sum(nil)
}

func signedFrame(key string, routing [][]byte, parts [4][]byte, buffers [][]byte) [][]byte {
	frames := make([][]byte, 0, len(routing)+6+len(buffers))
	frames = append(frames, routing...)
	frames = append(frames, []byte(delimiter), []byte(hex.EncodeToString(signature(key, parts[:]))))
	frames = append(frames, parts[:]...)
	return append(frames, buffers...)
}

// Authenticate original JSON bytes before decoding. Routing frames and opaque binary
// buffers are outside the Jupyter signature. The notebook reducer does not consume them.
func authenticate(key string, frames [][]byte) (message, bool) {
	delimiterIndex := -1
	for i, frame := range frames {
		if bytes.Equal(frame, []byte(delimiter)) {
			delimiterIndex = i
			break
		}
	}
	if delimiterIndex < 0 || len(frames)-delimiterIndex < 6 {
		return message{}, false
	}
	claimed := frames[delimiterIndex+1]
	if len(claimed) != sha256.Size*2 {
		return message{}, false
	}
	for _, char := range claimed {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return message{}, false
		}
	}
	parts := frames[delimiterIndex+2 : delimiterIndex+6]
	var digest [sha256.Size]byte
	if _, err := hex.Decode(digest[:], claimed); err != nil || !hmac.Equal(digest[:], signature(key, parts)) {
		return message{}, false
	}

	main, valid := decodeHeader(parts[0])
	if !valid || !json.Valid(parts[3]) {
		return message{}, false
	}
	incoming := message{header: main, content: bytes.Clone(parts[3])}
	if parent, valid := decodeHeader(parts[1]); valid {
		incoming.parent = &parent
	}
	return incoming, true
}

func outbound(key, session, id, msgType string, parent *header, content any, now time.Time) ([][]byte, error) {
	if id == "" {
		return nil, errors.New("missing Jupyter message id")
	}
	date := now.UTC()
	main, err := json.Marshal(header{
		MessageID: id, Username: "runtimelib", Session: session,
		Date: &date, Type: msgType, Version: "5.3",
	})
	if err != nil {
		return nil, err
	}
	parentBytes := []byte("{}")
	if parent != nil {
		parentBytes, err = json.Marshal(parent)
		if err != nil {
			return nil, err
		}
	}
	payload, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	return signedFrame(key, nil, [4][]byte{main, parentBytes, []byte("{}"), payload}, nil), nil
}
