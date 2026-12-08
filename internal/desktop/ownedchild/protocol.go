// Package ownedchild owns the explicit development daemon protocol. Frames are
// deployment selectors/readiness, never native receipts or process authority.
package ownedchild

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

const maxFrame = 65536
const Command = "desktop-owned"

type Artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type Start struct {
	Version       uint32        `json:"version"`
	DataDir       string        `json:"data_dir"`
	LogDir        string        `json:"log_dir"`
	UIAssetDir    string        `json:"ui_asset_dir"`
	SQLWorkerPath string        `json:"sql_worker_path"`
	Port          uint32        `json:"port"`
	Desktop       Artifact      `json:"desktop"`
	Daemon        Artifact      `json:"daemon"`
	PTYHolder     Artifact      `json:"pty_holder,omitzero"`
	SocketPath    string        `json:"socket_path"`
	Adoption      *StartupClaim `json:"adoption,omitempty"`
}
type Ready struct {
	Version uint32 `json:"version"`
	Address string `json:"address"`
}

func absolute(s string) bool { return filepath.IsAbs(s) && !strings.ContainsRune(s, 0) }
func validArtifact(a Artifact) bool {
	d, e := hex.DecodeString(a.SHA256)
	return absolute(a.Path) && e == nil && len(d) == 32
}
func (v Start) Validate() error {
	if v.Version != 1 || v.Port > 65535 || !absolute(v.DataDir) || !absolute(v.LogDir) || !absolute(v.UIAssetDir) || !absolute(v.SQLWorkerPath) || !absolute(v.SocketPath) || !validArtifact(v.Desktop) || !validArtifact(v.Daemon) {
		return errors.New("invalid owned daemon startup selectors")
	}
	if v.PTYHolder != (Artifact{}) && !validArtifact(v.PTYHolder) {
		return errors.New("invalid captured PTY holder artifact")
	}
	if v.Adoption != nil {
		c := v.Adoption
		digest := func(s string) bool {
			b, e := hex.DecodeString(s)
			return e == nil && len(b) == 32 && strings.ToLower(s) == s
		}
		if c.Version != 1 || !digest(c.Generation) || !digest(c.PreparedSHA256) || !digest(c.ActivationID) || !absolute(c.ProfileDirectory) || c.Inode == 0 || c.TargetAPIOrigin == "" {
			return errors.New("invalid selected first-activation claim")
		}
	}
	return nil
}
func (v Ready) Validate() error {
	h, p, e := net.SplitHostPort(v.Address)
	n, pe := strconv.ParseUint(p, 10, 16)
	ip := net.ParseIP(h)
	if v.Version != 1 || e != nil || pe != nil || n == 0 || ip == nil || !ip.IsLoopback() {
		return errors.New("owned daemon must advertise its actual bound loopback address")
	}
	return nil
}
func WriteStart(w io.Writer, v Start) error {
	if e := v.Validate(); e != nil {
		return e
	}
	return write(w, v)
}
func ReadStart(r io.Reader) (v Start, e error) {
	e = read(r, &v)
	if e == nil {
		e = v.Validate()
	}
	return
}
func WriteReady(w io.Writer, v Ready) error {
	if e := v.Validate(); e != nil {
		return e
	}
	return write(w, v)
}
func ReadReady(r io.Reader) (v Ready, e error) {
	e = read(r, &v)
	if e == nil {
		e = v.Validate()
	}
	return
}
func write(w io.Writer, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if len(b) > maxFrame {
		return errors.New("owned frame too large")
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(b)))
	if e = writeAll(w, h[:]); e != nil {
		return e
	}
	return writeAll(w, b)
}
func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, e := w.Write(b)
		if n < 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
func read(r io.Reader, v any) error {
	var h [4]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return e
	}
	n := binary.BigEndian.Uint32(h[:])
	if n == 0 || n > maxFrame {
		return errors.New("invalid owned frame length")
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(r, b); e != nil {
		return e
	}
	// Internal transport only: reject duplicate/unknown fields and trailing JSON,
	// including nested artifact selectors. This is not a Rust external DTO parser.
	scan := json.NewDecoder(bytes.NewReader(b))
	scan.UseNumber()
	if e := uniqueValue(scan); e != nil {
		return e
	}
	if _, e := scan.Token(); e != io.EOF {
		return errors.New("trailing owned frame data")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, start := v.(*Start); start {
		var members map[string]json.RawMessage
		if err := json.Unmarshal(b, &members); err != nil {
			return err
		}
		if raw, present := members["pty_holder"]; present {
			var artifact Artifact
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &artifact) != nil || !validArtifact(artifact) {
				return errors.New("present PTY holder must name a complete captured artifact")
			}
		}
	}
	return nil
}
func uniqueValue(d *json.Decoder) error {
	t, e := d.Token()
	if e != nil {
		return e
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return e
			}
			k, ok := key.(string)
			if !ok || seen[k] {
				return errors.New("duplicate owned frame field")
			}
			seen[k] = true
			if e = uniqueValue(d); e != nil {
				return e
			}
		}
	case '[':
		for d.More() {
			if e = uniqueValue(d); e != nil {
				return e
			}
		}
	default:
		return errors.New("invalid owned frame delimiter")
	}
	_, e = d.Token()
	return e
}
