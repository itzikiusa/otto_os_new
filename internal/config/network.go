package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"strconv"
	"strings"
)

const NetworkListenerSettingKey = "network_listener"

// NetworkListener describes the desired additional TLS-only IPv4 LAN lane.
// It is not proof of a bound listener and never replaces Config.Host/Port's
// primary loopback lane. Activation and live-port publication belong to boot.
type NetworkListener struct {
	Enabled bool
	Port    uint16
}

func (n NetworkListener) Address() string {
	return net.JoinHostPort("0.0.0.0", strconv.FormatUint(uint64(n.Port), 10))
}

// NetworkListenerFromSetting mirrors ottod's Value accessors. Only the boolean
// true opts in; only a JSON u64 representable as u16 overrides the primary port.
// nil means missing. Invalid JSON remains an error, as SettingsRepo.get is in
// source; valid scalar/array settings simply have no enabled object member.
func NetworkListenerFromSetting(raw json.RawMessage, primaryPort uint16) (NetworkListener, error) {
	n := NetworkListener{Port: primaryPort}
	if len(raw) == 0 {
		return n, nil
	}
	if _, e := serdejson.ParseValue(raw); e != nil {
		return n, e
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return n, nil
	}
	var value map[string]json.RawMessage
	if e := json.Unmarshal(raw, &value); e != nil {
		return n, e
	}
	n.Enabled = bytes.Equal(bytes.TrimSpace(value["enabled"]), []byte("true"))
	if !n.Enabled {
		return n, nil
	}
	port := value["port"]
	if serdejson.ValidateUnsigned(port, 16, "u16") == nil {
		// Validation has preserved Value's integer kind, including rejection of
		// -0 and integral f64 spellings that ParseUint alone could misclassify.
		v, e := strconv.ParseUint(string(bytes.TrimSpace(port)), 10, 16)
		if e == nil {
			n.Port = uint16(v)
		}
	}
	return n, nil
}

// NetworkTLSFiles is a pure description of source-managed certificate material.
// It neither reads nor creates files. Boot must load a complete existing pair,
// generate both files if either is missing, and abandon LAN serving on any TLS
// setup/load failure rather than falling back to plaintext.
type NetworkTLSFiles struct {
	CertPath, KeyPath       string
	SubjectAlternativeNames []string
	KeyMode                 os.FileMode
}

func (c Config) NetworkTLSFiles() NetworkTLSFiles {
	return NetworkTLSFiles{
		CertPath:                transcript.JoinPath(c.DataDir, "tls", "cert.pem"),
		KeyPath:                 transcript.JoinPath(c.DataDir, "tls", "key.pem"),
		SubjectAlternativeNames: []string{"localhost", "otto.local", "127.0.0.1"},
		KeyMode:                 0600,
	}
}

func (NetworkTLSFiles) NeedsGeneration(certExists, keyExists bool) bool {
	return !certExists || !keyExists
}

// CertificateFingerprint is source's lower-case, colon-separated SHA-256 of
// certificate DER bytes. It is diagnostic metadata, not certificate validation.
func CertificateFingerprint(der []byte) string {
	digest := sha256.Sum256(der)
	encoded := hex.EncodeToString(digest[:])
	parts := make([]string, sha256.Size)
	for i := range parts {
		parts[i] = encoded[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

// PEMCertificateFingerprint selects the first decodable CERTIFICATE block,
// ignoring other PEM item types. Like source it fingerprints DER without
// accepting that as proof the certificate/key pair can be loaded for TLS.
func PEMCertificateFingerprint(raw []byte) (string, bool) {
	for {
		block, rest := pem.Decode(raw)
		if block == nil {
			return "", false
		}
		if block.Type == "CERTIFICATE" {
			return CertificateFingerprint(block.Bytes), true
		}
		raw = rest
	}
}
