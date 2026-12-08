package bridge

import (
	"context"
	"encoding/json"
	"otto/internal/serdejson"
)

// ContinuityService is Go composition authority, never a Wails global binding.
// The concrete native host must bind its actual Transport/registry/target store
// and keep every same-origin document gated until a durable selected commit.
type ContinuityService interface {
	ContinuityStatus(context.Context, Caller) (any, error)
	ContinuityBegin(context.Context, Caller) (any, error)
	ContinuityAssert(context.Context, Caller, string) (any, error)
	ContinuityDataReady(context.Context, Caller, string, string, string) (any, error)
	ContinuityCommit(context.Context, Caller, string, string) (any, error)
	ContinuityAbort(context.Context, Caller, string, bool) (any, error)
}

func continuityArgs(raw json.RawMessage, fields ...serdejson.Field) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	value, err := serdejson.Parse(raw, serdejson.Schema{Name: "ContinuityArgs", DenyUnknown: true, Fields: fields})
	if err != nil {
		return nil, ErrArguments
	}
	return value, nil
}
func (t *Transport) installContinuity(service ContinuityService) {
	if service == nil {
		return
	}
	for _, command := range []string{"continuity_status", "continuity_begin", "continuity_assert", "continuity_data_ready", "continuity_commit", "continuity_abort"} {
		command := command
		t.handlers[command] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
			fields := []serdejson.Field{}
			if command == "continuity_assert" || command == "continuity_data_ready" || command == "continuity_commit" || command == "continuity_abort" {
				fields = append(fields, serdejson.Field{Name: "lease", Kind: serdejson.String, Required: true})
			}
			if command == "continuity_commit" || command == "continuity_data_ready" {
				fields = append(fields, serdejson.Field{Name: "readback_digest", Kind: serdejson.String, Required: true})
			}
			if command == "continuity_data_ready" {
				fields = append(fields, serdejson.Field{Name: "receipt_digest", Kind: serdejson.String, Required: true})
			}
			if command == "continuity_abort" {
				fields = append(fields, serdejson.Field{Name: "rollback_complete", Kind: serdejson.Bool, Required: true})
			}
			values, err := continuityArgs(raw, fields...)
			if err != nil {
				return nil, err
			}
			var lease, digest, receipt string
			var rollback bool
			if v, ok := values["lease"]; ok {
				if json.Unmarshal(v, &lease) != nil || len(lease) < 32 || len(lease) > 256 {
					return nil, ErrArguments
				}
			}
			if v, ok := values["readback_digest"]; ok {
				if json.Unmarshal(v, &digest) != nil || len(digest) != 64 {
					return nil, ErrArguments
				}
				for _, c := range digest {
					if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
						return nil, ErrArguments
					}
				}
			}
			if v, ok := values["receipt_digest"]; ok {
				if json.Unmarshal(v, &receipt) != nil || len(receipt) != 64 {
					return nil, ErrArguments
				}
				for _, c := range receipt {
					if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
						return nil, ErrArguments
					}
				}
			}
			if v, ok := values["rollback_complete"]; ok {
				if json.Unmarshal(v, &rollback) != nil {
					return nil, ErrArguments
				}
			}
			switch command {
			case "continuity_status":
				return service.ContinuityStatus(ctx, caller)
			case "continuity_begin":
				return service.ContinuityBegin(ctx, caller)
			case "continuity_assert":
				return service.ContinuityAssert(ctx, caller, lease)
			case "continuity_data_ready":
				return service.ContinuityDataReady(ctx, caller, lease, digest, receipt)
			case "continuity_commit":
				return service.ContinuityCommit(ctx, caller, lease, digest)
			case "continuity_abort":
				return service.ContinuityAbort(ctx, caller, lease, rollback)
			}
			return nil, ErrUnknownCommand
		}
	}
}
