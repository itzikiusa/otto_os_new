package reportdelivery

import (
	"otto/internal/channels"
	"otto/internal/secrets"
	"testing"
)

func TestDeliveryUsesExactConstructedCredentialAndTransportAuthority(t *testing.T) {
	transports := channels.NewTransports(channels.TransportOptions{})
	service, o, _, _ := fixture(t, transports)
	if !service.UsesTransports(transports) || !service.UsesSecrets(o.Secrets) {
		t.Fatal("actual captured authority rejected")
	}
	copied := *transports
	if service.UsesTransports(&copied) || service.UsesTransports(channels.NewTransports(channels.TransportOptions{})) || service.UsesTransports(nil) {
		t.Fatal("different transport authority accepted")
	}
	if service.UsesSecrets(secrets.NewFileStore(t.TempDir())) || service.UsesSecrets(nil) {
		t.Fatal("foreign credential authority accepted")
	}
	var nilStore *secrets.FileStore
	if service.UsesSecrets(nilStore) {
		t.Fatal("typed nil credentials accepted")
	}
	var nilService *Service
	for _, s := range []*Service{nilService, {}} {
		if s.UsesSecrets(o.Secrets) || s.UsesTransports(transports) {
			t.Fatal("uninitialized authority accepted")
		}
	}
	zero := &channels.Transports{}
	if (&Service{o: Options{Transports: zero}}).UsesTransports(zero) {
		t.Fatal("zero transport accepted")
	}
}
