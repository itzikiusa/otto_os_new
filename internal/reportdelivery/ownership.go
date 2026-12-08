package reportdelivery

import (
	"otto/internal/channels"
	"otto/internal/secrets"
	"reflect"
)

// These immutable identity checks do not read credentials, issue requests or
// claim runtime liveness. A borrower must join before this service's Close.
func (s *Service) UsesTransports(transports *channels.Transports) bool {
	return s != nil && transports != nil && transports.Ready() && s.o.Transports == transports
}
func (s *Service) UsesSecrets(store secrets.SecretStore) bool {
	if s == nil || nilSecrets(store) || nilSecrets(s.o.Secrets) {
		return false
	}
	typ := reflect.TypeOf(store)
	return typ == reflect.TypeOf(s.o.Secrets) && typ.Comparable() && s.o.Secrets == store
}
