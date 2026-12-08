package personalagents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/automation"
	"otto/internal/orderedjson"
)

const (
	deliveryWorkerProtocolVersion = 1
	maxDeliveryWorkerReportBytes  = 2 * 1024 * 1024
	maxDeliveryPrevHashBytes      = 256
	deliveryReportHashLen         = 3 + 64 + 1 + 3 + 16
)

// DeliveryPlanInput carries the host's run settlement inputs for notify-on-change
// hashing and delivery deduplication. When crossing an installed worker seam,
// only the SHA-256 destination digest and a closed destination kind tag leave
// the daemon; webhook URLs, chat IDs, email addresses, slack_as_me channels,
// and secret references stay strictly in the host.
type DeliveryPlanInput struct {
	Destination    json.RawMessage
	Mode           string
	Report         string
	PrevReportHash *string
	ReportError    bool
}

// DeliveryDecision is the host-verified report hash and delivery action for a
// single completed Personal Agent run.
type DeliveryDecision struct {
	ReportHash      string
	Deliver         bool
	SkippedDelivery bool
}

// DeliveryPlannerFunc computes the DeliveryDecision for one settled run using
// an optional verified installed worker. Returning an error declines cleanly
// so Engine.planRunDelivery falls back transparently to nativeDeliveryDecision.
type DeliveryPlannerFunc func(ctx context.Context, in DeliveryPlanInput) (DeliveryDecision, error)

type deliveryWorkerRequest struct {
	Version int                  `json:"version"`
	Input   deliveryWorkerOpData `json:"input"`
}

type deliveryWorkerOpData struct {
	Op       string                `json:"op"`
	Delivery deliveryWorkerPayload `json:"delivery"`
}

type deliveryWorkerPayload struct {
	DestinationDigest string  `json:"destination_digest"`
	DestinationKind   string  `json:"destination_kind"`
	Mode              string  `json:"mode"`
	Report            string  `json:"report"`
	PrevReportHash    *string `json:"prev_report_hash,omitempty"`
	ReportError       bool    `json:"report_error"`
}

type deliveryWorkerPlan struct {
	ReportHash             string `json:"report_hash"`
	Unchanged              bool   `json:"unchanged"`
	Deliver                bool   `json:"deliver"`
	SkippedDelivery        bool   `json:"skipped_delivery"`
	LegacySipHashCandidate bool   `json:"legacy_siphash_candidate"`
}

type deliveryWorkerResponse struct {
	Version int `json:"version"`
	Output  *struct {
		Value deliveryWorkerPlan `json:"value"`
	} `json:"output"`
	Error string `json:"error"`
}

func destinationDigestAndKind(destination json.RawMessage) (string, string, error) {
	if destination == nil {
		destination = json.RawMessage("null")
	}
	v, err := orderedjson.Decode(destination)
	if err != nil {
		return "", "", err
	}
	b, err := orderedjson.Marshal(v)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(b)
	kind := "none"
	if obj, ok := v.(*orderedjson.Object); ok {
		if rawType, exists := obj.Get("type"); exists {
			if s, ok := rawType.(string); ok {
				switch s {
				case "none", "slack", "telegram", "email", "webhook":
					kind = s
				default:
					kind = "other"
				}
			}
		}
	}
	return hex.EncodeToString(sum[:]), kind, nil
}

func isLowerHexLen(s string, want int) bool {
	if len(s) != want {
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

// acceptsDeliveryPlan verifies every host security and deduplication invariant
// on the worker's reply (matching Rust personal_agents_engine/delivery.rs) so a
// stale, buggy, or legacy-SipHash reply declines cleanly to native evaluation.
func acceptsDeliveryPlan(plan deliveryWorkerPlan, destDigest, destKind, mode string, prevHash *string, reportErr bool) bool {
	if plan.LegacySipHashCandidate || len(plan.ReportHash) != deliveryReportHashLen {
		return false
	}
	rest, ok := strings.CutPrefix(plan.ReportHash, "d1:")
	if !ok {
		return false
	}
	rest, ok = strings.CutPrefix(rest, destDigest)
	if !ok {
		return false
	}
	digest, ok := strings.CutPrefix(rest, ":s1:")
	if !ok || !isLowerHexLen(digest, 16) {
		return false
	}
	expectedUnchanged := false
	if prevHash != nil {
		prefix := "d1:" + destDigest + ":"
		if stored, ok := strings.CutPrefix(*prevHash, prefix); ok {
			if r, versioned := strings.CutPrefix(stored, "s1:"); versioned {
				expectedUnchanged = r == digest
			} else if stored == digest {
				expectedUnchanged = true
			} else if isLowerHexLen(stored, 16) {
				// Legacy unprefixed 16-hex SipHash candidate requires host fallback.
				return false
			}
		}
	}
	if plan.Unchanged != expectedUnchanged {
		return false
	}
	if plan.Deliver && plan.SkippedDelivery {
		return false
	}
	if reportErr {
		return !plan.Deliver && !plan.SkippedDelivery
	}
	if mode == "proactive" || plan.Unchanged {
		return !plan.Deliver && plan.SkippedDelivery
	}
	if destKind == "none" {
		return !plan.Deliver && !plan.SkippedDelivery
	}
	return plan.Deliver && !plan.SkippedDelivery
}

func nativeDeliveryDecision(destination json.RawMessage, mode, report string, prevHash *string, reportErr bool) (DeliveryDecision, error) {
	hash, err := DestinationReportHash(destination, automation.ReportHash(report))
	if err != nil {
		return DeliveryDecision{}, err
	}
	_, destKind, _ := destinationDigestAndKind(destination)
	unchanged := false
	if prevHash != nil {
		if content := ContentHashForDestination(destination, *prevHash); content != nil {
			unchanged = automation.ReportHashMatches(*content, report)
		}
	}
	if reportErr {
		return DeliveryDecision{ReportHash: hash, Deliver: false, SkippedDelivery: false}, nil
	}
	if unchanged || mode == "proactive" {
		return DeliveryDecision{ReportHash: hash, Deliver: false, SkippedDelivery: true}, nil
	}
	return DeliveryDecision{ReportHash: hash, Deliver: destKind != "none", SkippedDelivery: false}, nil
}

// NewProtocolDeliveryPlanner builds a stateless DeliveryPlannerFunc backed by
// an injected worker_protocol=1 NDJSON transport (such as the installed
// otto-plugin-personal-agents worker).
func NewProtocolDeliveryPlanner(exchange func(context.Context, []byte) ([]byte, error)) DeliveryPlannerFunc {
	return func(ctx context.Context, in DeliveryPlanInput) (DeliveryDecision, error) {
		if exchange == nil {
			return DeliveryDecision{}, errors.New("delivery worker exchange not configured")
		}
		if len(in.Report) > maxDeliveryWorkerReportBytes {
			return DeliveryDecision{}, errors.New("delivery report exceeds worker size bound")
		}
		if in.PrevReportHash != nil && len(*in.PrevReportHash) > maxDeliveryPrevHashBytes {
			return DeliveryDecision{}, errors.New("delivery previous report hash exceeds worker bound")
		}
		switch in.Mode {
		case "scheduled", "directed", "proactive":
		default:
			return DeliveryDecision{}, errors.New("unsupported delivery mode for worker")
		}
		destDigest, destKind, err := destinationDigestAndKind(in.Destination)
		if err != nil {
			return DeliveryDecision{}, err
		}
		frame, err := json.Marshal(deliveryWorkerRequest{
			Version: deliveryWorkerProtocolVersion,
			Input: deliveryWorkerOpData{
				Op: "delivery",
				Delivery: deliveryWorkerPayload{
					DestinationDigest: destDigest,
					DestinationKind:   destKind,
					Mode:              in.Mode,
					Report:            in.Report,
					PrevReportHash:    in.PrevReportHash,
					ReportError:       in.ReportError,
				},
			},
		})
		if err != nil {
			return DeliveryDecision{}, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return DeliveryDecision{}, err
		}
		var reply deliveryWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return DeliveryDecision{}, err
		}
		if reply.Version != deliveryWorkerProtocolVersion || reply.Error != "" || reply.Output == nil {
			return DeliveryDecision{}, errors.New("delivery worker declined plan")
		}
		plan := reply.Output.Value
		if !acceptsDeliveryPlan(plan, destDigest, destKind, in.Mode, in.PrevReportHash, in.ReportError) {
			return DeliveryDecision{}, errors.New("delivery worker violated host invariants")
		}
		return DeliveryDecision{
			ReportHash:      plan.ReportHash,
			Deliver:         plan.Deliver,
			SkippedDelivery: plan.SkippedDelivery,
		}, nil
	}
}
