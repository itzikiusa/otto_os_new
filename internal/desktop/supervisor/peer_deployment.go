package supervisor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"otto/internal/serdejson"
)

// PeerArtifact selects host-captured bytes. It is not a process identity or an
// IPC registration receipt. Paths retain their captured OS alias spelling.
type PeerArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// PeerDeployment is a copied installation plan. Readiness still requires the
// authenticated kernel-peer registration handshake against these exact bytes.
type PeerDeployment struct {
	Desktop                PeerArtifact `json:"desktop"`
	Daemon                 PeerArtifact `json:"daemon"`
	PTYHolder              PeerArtifact `json:"pty_holder,omitzero"`
	SocketPath             string       `json:"socket_path"`
	AllowWailsNativeOrigin bool         `json:"allow_wails_native_origin"`
}
type peerDescriptor struct {
	Schema uint32         `json:"schema"`
	UID    uint32         `json:"uid"`
	Peer   PeerDeployment `json:"peer"`
}

const peerDescriptorName = "desktop-peer.json"
const PeerDescriptorEnvironment = "OTTO_DESKTOP_PEER_DESCRIPTOR"

var peerArtifactSchema = serdejson.Schema{Name: "PeerArtifact", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "path", Kind: serdejson.String, Required: true}, {Name: "sha256", Kind: serdejson.String, Required: true},
}}
var peerDeploymentSchema = serdejson.Schema{Name: "PeerDeployment", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "desktop", Kind: serdejson.Struct, Schema: &peerArtifactSchema, Required: true},
	{Name: "daemon", Kind: serdejson.Struct, Schema: &peerArtifactSchema, Required: true},
	{Name: "pty_holder", Kind: serdejson.Struct, Schema: &peerArtifactSchema},
	{Name: "socket_path", Kind: serdejson.String, Required: true}, {Name: "allow_wails_native_origin", Kind: serdejson.Bool, Required: true},
}}
var peerDescriptorSchema = serdejson.Schema{Name: "DesktopPeerDescriptor", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "schema", Kind: serdejson.Uint32, Required: true}, {Name: "uid", Kind: serdejson.Uint32, Required: true},
	{Name: "peer", Kind: serdejson.Struct, Schema: &peerDeploymentSchema, Required: true},
}}

func validatePeerSyntax(p PeerDeployment) error {
	if !filepath.IsAbs(p.SocketPath) || bytes.IndexByte([]byte(p.SocketPath), 0) >= 0 {
		return errors.New("absolute peer socket required")
	}
	artifacts := []PeerArtifact{p.Desktop, p.Daemon}
	if p.PTYHolder != (PeerArtifact{}) {
		artifacts = append(artifacts, p.PTYHolder)
	}
	for _, a := range artifacts {
		if !filepath.IsAbs(a.Path) || bytes.IndexByte([]byte(a.Path), 0) >= 0 || !validDigest(a.SHA256) {
			return errors.New("invalid captured peer artifact")
		}
	}
	return nil
}
func parsePeerDescriptor(raw []byte) (peerDescriptor, error) {
	var d peerDescriptor
	if _, err := serdejson.Parse(raw, peerDescriptorSchema); err != nil {
		return d, err
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, err
	}
	if d.Schema != 1 {
		return d, errors.New("unsupported desktop peer descriptor")
	}
	var envelope struct {
		Peer map[string]json.RawMessage `json:"peer"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return d, err
	}
	if _, present := envelope.Peer["pty_holder"]; present && d.Peer.PTYHolder == (PeerArtifact{}) {
		return d, errors.New("present peer PTY holder must select a captured artifact")
	}
	return d, validatePeerSyntax(d.Peer)
}

// Verify followed executable aliases without lexical cleaning. The actual IPC
// handshake separately pins the selected file against the kernel process fact.
func verifyPeerArtifact(a PeerArtifact) error {
	f, err := os.OpenFile(a.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0111 == 0 {
		return errors.New("peer artifact must be executable regular file")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	selected, err := os.Stat(a.Path)
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || !os.SameFile(before, selected) || before.Size() != after.Size() || before.ModTime() != after.ModTime() || before.Mode() != after.Mode() || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return errors.New("captured peer artifact changed")
	}
	return nil
}
func preparePeer(o Options, set *artifactSet) error {
	if o.Peer == nil {
		return nil
	}
	p := *o.Peer
	if err := validatePeerSyntax(p); err != nil {
		return err
	}
	if p.Daemon.Path != rawJoin(o.DataDir, "bin/current/ottod") {
		return errors.New("peer daemon must select deployed current artifact")
	}
	selected := false
	for _, a := range set.files {
		if a.Path == "ottod" && a.SHA256 == p.Daemon.SHA256 {
			selected = true
		}
	}
	if !selected {
		return errors.New("peer daemon hash differs from selected deployment")
	}
	holderSelected := false
	for _, artifact := range set.files {
		if artifact.Path == "otto-pty-holder" {
			holderSelected = true
			if p.PTYHolder.Path != rawJoin(o.DataDir, "bin/current/otto-pty-holder") || p.PTYHolder.SHA256 != artifact.SHA256 {
				return errors.New("peer PTY holder differs from selected deployment")
			}
		}
	}
	if !holderSelected && p.PTYHolder != (PeerArtifact{}) {
		return errors.New("peer PTY holder role missing from selected deployment")
	}
	if err := verifyPeerArtifact(p.Desktop); err != nil {
		return err
	}
	set.peer, _ = json.Marshal(peerDescriptor{Schema: 1, UID: o.UID, Peer: p})
	set.id = generationID(set.records, set.peer)
	return nil
}
func generationID(records []artifactRecord, peer json.RawMessage) string {
	if len(peer) == 0 {
		raw, _ := json.Marshal(records)
		return digest(raw)
	}
	raw, _ := json.Marshal(struct {
		Files []artifactRecord `json:"files"`
		Peer  json.RawMessage  `json:"peer"`
	}{records, peer})
	return digest(raw)
}

// ReadPeerDeployment accepts only an owner-private descriptor in a verified
// immutable generation, then verifies both selected artifacts. It issues no
// native process capability and performs no registration or mode transition.
func ReadPeerDeployment(path string, ownerUID uint32) (PeerDeployment, error) {
	var zero PeerDeployment
	if !filepath.IsAbs(path) {
		return zero, errors.New("absolute desktop peer descriptor required")
	}
	f, err := openRegular(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return zero, err
	}
	unix, ok := st.Sys().(*syscall.Stat_t)
	if !ok || unix.Uid != ownerUID || st.Mode().Perm() != 0600 {
		return zero, errors.New("desktop peer descriptor is not owner-private")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return zero, err
	}
	if len(raw) > 65536 {
		return zero, errors.New("desktop peer descriptor frame too large")
	}
	d, err := parsePeerDescriptor(raw)
	if err != nil {
		return zero, err
	}
	if d.UID != ownerUID {
		return zero, errors.New("desktop peer descriptor owner changed")
	}
	dir, err := filepath.EvalSymlinks(capturedParent(path))
	if err != nil {
		return zero, err
	}
	if filepath.Base(path) != peerDescriptorName || !validDigest(filepath.Base(dir)) {
		return zero, errors.New("desktop peer descriptor outside immutable generation")
	}
	if err = (&Service{}).verifyGeneration(dir, filepath.Base(dir)); err != nil {
		return zero, err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(st, current) {
		return zero, errors.New("desktop peer descriptor replaced")
	}
	artifacts := []PeerArtifact{d.Peer.Desktop, d.Peer.Daemon}
	if d.Peer.PTYHolder != (PeerArtifact{}) {
		artifacts = append(artifacts, d.Peer.PTYHolder)
	}
	for _, a := range artifacts {
		if err = verifyPeerArtifact(a); err != nil {
			return zero, err
		}
	}
	return d.Peer, nil
}
func (h *Host) PeerDeployment() (PeerDeployment, bool) {
	if h == nil {
		return PeerDeployment{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.service == nil || h.service.options.Peer == nil {
		return PeerDeployment{}, false
	}
	return *h.service.options.Peer, true
}
func (h *Host) GenerationID() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.service == nil {
		return ""
	}
	return h.service.set.id
}
