package session

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rooms/capability"
	"otto/internal/sessionmodel"
)

func OwnerAuth(a auth.Context) error {
	if a.Scope != nil || a.MCPOnly || a.MCPScope != nil || a.MCPInternal || a.ManagedSessionID != nil || a.RealUser.ID != a.EffectiveUser.ID {
		return forbidden("Rooms require a normal session-owner credential")
	}
	return nil
}
func Eligible(row sessionmodel.Session) error {
	if row.Kind != sessionmodel.Agent || row.ConnectionID != nil {
		return forbidden("Only local agent and shell sessions can host rooms")
	}
	var value any
	if len(row.Meta) > 0 {
		var err error
		value, err = orderedjson.Decode(row.Meta)
		if err != nil {
			return core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
		}
	}
	if object, ok := value.(*orderedjson.Object); ok {
		for _, key := range []string{"k8s", "aws", "connection_id"} {
			if _, exists := object.Get(key); exists {
				return forbidden("Only local agent and shell sessions can host rooms")
			}
		}
		source, _ := object.Get("source")
		if source == "db_assist" {
			return forbidden("Only local agent and shell sessions can host rooms")
		}
	}
	return nil
}
func SocketToken(headers http.Header) (string, error) {
	return capability.SocketToken(headers, "otto-room")
}
