package cadence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"unicode"
)

const (
	MaxDeliveryReportBytes = 2 * 1024 * 1024
	MaxPrevReportHashBytes = 256
	reportHashPrefixV1     = "s1:"
)

// DeliveryInput carries only scope-free delivery inputs: the host hashes the
// serialized destination locally and normalizes its type to a closed tag so
// webhook URLs, chat IDs, emails, slack_as_me channels and secret references
// never cross the worker boundary.
type DeliveryInput struct {
	DestinationDigest string  `json:"destination_digest"`
	DestinationKind   string  `json:"destination_kind"`
	Mode              string  `json:"mode"`
	Report            string  `json:"report"`
	PrevReportHash    *string `json:"prev_report_hash,omitempty"`
	ReportError       bool    `json:"report_error"`
}

// DeliveryPlan is the notify-on-change hash and delivery action for a single
// completed personal-agent run. The host retains secret access, persistence,
// observer signals and actual outward delivery.
type DeliveryPlan struct {
	ReportHash             string `json:"report_hash"`
	Unchanged              bool   `json:"unchanged"`
	Deliver                bool   `json:"deliver"`
	SkippedDelivery        bool   `json:"skipped_delivery"`
	LegacySipHashCandidate bool   `json:"legacy_siphash_candidate,omitempty"`
}

// ReportHash returns the versioned whitespace-normalized SHA-256 content hash
// ("s1:<16 lowercase hex>") matching otto-automation report_delivery::report_hash.
func ReportHash(report string) string {
	return reportHashPrefixV1 + sha256Normalized16(report)
}

// DestinationReportHash binds a content hash to a 64-hex SHA-256 destination digest
// matching otto-assistant personal_agents_engine::destination_report_hash.
func DestinationReportHash(destinationDigest, contentHash string) string {
	return "d1:" + destinationDigest + ":" + contentHash
}

// PlanDelivery validates the bounded delivery inputs and returns the exact
// destination-bound report hash and notify-on-change delivery decision.
func PlanDelivery(in DeliveryInput) (DeliveryPlan, error) {
	if !isLowerHex(in.DestinationDigest, 64) {
		return DeliveryPlan{}, errors.New("invalid delivery destination digest")
	}
	switch in.DestinationKind {
	case "none", "slack", "telegram", "email", "webhook", "other":
	default:
		return DeliveryPlan{}, errors.New("invalid delivery destination kind")
	}
	switch in.Mode {
	case "scheduled", "directed", "proactive":
	default:
		return DeliveryPlan{}, errors.New("invalid delivery mode")
	}
	if len(in.Report) > MaxDeliveryReportBytes {
		return DeliveryPlan{}, errors.New("delivery report exceeds size limit")
	}
	if in.PrevReportHash != nil && len(*in.PrevReportHash) > MaxPrevReportHashBytes {
		return DeliveryPlan{}, errors.New("invalid previous report hash")
	}

	digest := sha256Normalized16(in.Report)
	contentHash := reportHashPrefixV1 + digest
	reportHash := DestinationReportHash(in.DestinationDigest, contentHash)

	unchanged := false
	legacySipHashCandidate := false
	if in.PrevReportHash != nil {
		prefix := DestinationReportHash(in.DestinationDigest, "")
		if stored, ok := strings.CutPrefix(*in.PrevReportHash, prefix); ok {
			if rest, versioned := strings.CutPrefix(stored, reportHashPrefixV1); versioned {
				unchanged = rest == digest
			} else if stored == digest {
				unchanged = true
			} else if isLowerHex(stored, 16) {
				// An unprefixed 16-hex token under a d1: prefix could be a legacy
				// Rust DefaultHasher SipHash value; defer to host verification.
				legacySipHashCandidate = true
			}
		}
	}

	var deliver, skipped bool
	switch {
	case in.ReportError:
		deliver = false
		skipped = false
	case unchanged || in.Mode == "proactive":
		deliver = false
		skipped = true
	default:
		deliver = in.DestinationKind != "none"
		skipped = false
	}

	return DeliveryPlan{
		ReportHash:             reportHash,
		Unchanged:              unchanged,
		Deliver:                deliver,
		SkippedDelivery:        skipped,
		LegacySipHashCandidate: legacySipHashCandidate,
	}, nil
}

// sha256Normalized16 streams Unicode White_Space-delimited tokens into SHA-256
// separated by single ASCII spaces and returns the first 8 bytes as 16 lowercase
// hex chars, matching Rust's str::split_whitespace() + Sha256[..8].
func sha256Normalized16(report string) string {
	h := sha256.New()
	tokStart := -1
	wroteAny := false
	for i, r := range report {
		if unicode.Is(unicode.White_Space, r) {
			if tokStart >= 0 {
				if wroteAny {
					_, _ = io.WriteString(h, " ")
				}
				_, _ = io.WriteString(h, report[tokStart:i])
				wroteAny = true
				tokStart = -1
			}
			continue
		}
		if tokStart < 0 {
			tokStart = i
		}
	}
	if tokStart >= 0 {
		if wroteAny {
			_, _ = io.WriteString(h, " ")
		}
		_, _ = io.WriteString(h, report[tokStart:])
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}

func isLowerHex(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
