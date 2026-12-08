package session

import (
	"net/http"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
)

func TestOnlyExactOrdinaryRoomSubprotocolPairAccepted(t *testing.T) {
	token := strings.Repeat("t", 43)
	headers := http.Header{}
	if _, err := SocketToken(headers); err == nil {
		t.Fatal("missing capability accepted")
	}
	headers.Set("Authorization", "Bearer owner-token")
	if _, err := SocketToken(headers); err == nil {
		t.Fatal("bearer used as room capability")
	}
	headers.Set("Sec-WebSocket-Protocol", "otto-room, "+token)
	if got, err := SocketToken(headers); err != nil || got != token {
		t.Fatal("ordinary room protocol", err)
	}
	for _, value := range []string{"otto-game, " + token, "otto-room, " + token + ", extra"} {
		headers.Set("Sec-WebSocket-Protocol", value)
		if _, err := SocketToken(headers); err == nil {
			t.Fatal("wrong protocol accepted")
		}
	}
}
func TestRoomEligibleUsesActualAgentKindAndMetadataKeyPresence(t *testing.T) {
	for _, meta := range []string{`{}`, `[]`, `null`} {
		if err := Eligible(sessionmodel.Session{Kind: sessionmodel.Agent, Meta: []byte(meta)}); err != nil {
			t.Fatal("local source session refused", err)
		}
	}
	for _, meta := range []string{`{"k8s":null}`, `{"aws":false}`, `{"connection_id":null}`, `{"source":"db_assist"}`} {
		if err := Eligible(sessionmodel.Session{Kind: sessionmodel.Agent, Meta: []byte(meta)}); err == nil {
			t.Fatal("remote/DB assistant accepted")
		}
	}
	if err := Eligible(sessionmodel.Session{Kind: sessionmodel.Connection, Meta: []byte(`{}`)}); err == nil {
		t.Fatal("connection session accepted")
	}
}
