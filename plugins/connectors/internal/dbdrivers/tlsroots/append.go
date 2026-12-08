package tlsroots

import (
	"crypto/x509"
	"errors"
)

// AppendToPool supplements the supplied trust store with the frozen Mozilla
// anchors, including parsed trust-anchor constraints. Existing roots remain.
func AppendToPool(pool *x509.CertPool) error {
	if pool == nil {
		return errors.New("nil certificate pool")
	}
	certs, e := mozillaCertificates()
	if e != nil {
		return e
	}
	for _, cert := range certs {
		pool.AddCert(cert)
	}
	return nil
}
