package native

import (
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"strings"
)

type SecurityProtocol string

const (
	Plaintext     SecurityProtocol = "plaintext"
	SSL           SecurityProtocol = "ssl"
	SASLPlaintext SecurityProtocol = "sasl_plaintext"
	SASLSSL       SecurityProtocol = "sasl_ssl"
)

var securityVariants = []string{"plaintext", "ssl", "sasl_plaintext", "sasl_ssl"}

func ParseSecurityProtocol(s string) (SecurityProtocol, bool) {
	for _, v := range securityVariants {
		if s == v {
			return SecurityProtocol(s), true
		}
	}
	return "", false
}
func (p SecurityProtocol) String() string {
	if p == "" {
		return "plaintext"
	}
	return string(p)
}
func (p SecurityProtocol) Librdkafka() string           { return strings.ToUpper(p.String()) }
func (p SecurityProtocol) UsesSASL() bool               { return p == SASLPlaintext || p == SASLSSL }
func (p SecurityProtocol) UsesTLS() bool                { return p == SSL || p == SASLSSL }
func (p SecurityProtocol) MarshalJSON() ([]byte, error) { return json.Marshal(p.String()) }
func (p *SecurityProtocol) UnmarshalJSON(b []byte) error {
	s, e := serdejson.ParseEnum(b, securityVariants)
	if e == nil {
		*p = SecurityProtocol(s)
	}
	return e
}

type SASLMechanism string

const (
	Plain       SASLMechanism = "plain"
	ScramSHA256 SASLMechanism = "scram_sha_256"
	ScramSHA512 SASLMechanism = "scram_sha_512"
)

var saslVariants = []string{"plain", "scram_sha_256", "scram_sha_512"}

func ParseSASLMechanism(s string) (SASLMechanism, bool) {
	for _, v := range saslVariants {
		if s == v {
			return SASLMechanism(s), true
		}
	}
	return "", false
}
func (p SASLMechanism) String() string {
	if p == "" {
		return "plain"
	}
	return string(p)
}
func (p SASLMechanism) Librdkafka() string {
	switch p {
	case ScramSHA256:
		return "SCRAM-SHA-256"
	case ScramSHA512:
		return "SCRAM-SHA-512"
	default:
		return "PLAIN"
	}
}
func (p SASLMechanism) MarshalJSON() ([]byte, error) { return json.Marshal(p.String()) }
func (p *SASLMechanism) UnmarshalJSON(b []byte) error {
	s, e := serdejson.ParseEnum(b, saslVariants)
	if e == nil {
		*p = SASLMechanism(s)
	}
	return e
}

type ValueFormat string

const (
	Auto     ValueFormat = "auto"
	JSON     ValueFormat = "json"
	UTF8     ValueFormat = "utf8"
	Hex      ValueFormat = "hex"
	Base64   ValueFormat = "base64"
	Protobuf ValueFormat = "protobuf"
	Avro     ValueFormat = "avro"
)

func (p ValueFormat) String() string {
	if p == "" {
		return "auto"
	}
	return string(p)
}
func (p ValueFormat) MarshalJSON() ([]byte, error) { return json.Marshal(p.String()) }
func (p *ValueFormat) UnmarshalJSON(b []byte) error {
	s, e := serdejson.ParseEnum(b, []string{"auto", "json", "utf8", "hex", "base64", "protobuf", "avro"})
	if e == nil {
		*p = ValueFormat(s)
	}
	return e
}
