package netguard

import (
	"maps"
	"net/http"
)

// cloneTransportConfig copies the public Go1.27 transport configuration without
// calling Transport.Clone: Clone initializes HTTP/2 on its source transport.
// No connection pools, synchronization state or private protocol registrations
// are copied. The explicit candidate registers only on the returned instance.
func cloneTransportConfig(t *http.Transport) *http.Transport {
	t2 := &http.Transport{
		Proxy:                  t.Proxy,
		OnProxyConnectResponse: t.OnProxyConnectResponse,
		DialContext:            t.DialContext,
		Dial:                   t.Dial,
		DialTLS:                t.DialTLS,
		DialTLSContext:         t.DialTLSContext,
		TLSHandshakeTimeout:    t.TLSHandshakeTimeout,
		DisableKeepAlives:      t.DisableKeepAlives,
		DisableCompression:     t.DisableCompression,
		MaxIdleConns:           t.MaxIdleConns,
		MaxIdleConnsPerHost:    t.MaxIdleConnsPerHost,
		MaxConnsPerHost:        t.MaxConnsPerHost,
		IdleConnTimeout:        t.IdleConnTimeout,
		ResponseHeaderTimeout:  t.ResponseHeaderTimeout,
		ExpectContinueTimeout:  t.ExpectContinueTimeout,
		ProxyConnectHeader:     t.ProxyConnectHeader.Clone(),
		GetProxyConnectHeader:  t.GetProxyConnectHeader,
		MaxResponseHeaderBytes: t.MaxResponseHeaderBytes,
		ForceAttemptHTTP2:      t.ForceAttemptHTTP2,
		WriteBufferSize:        t.WriteBufferSize,
		ReadBufferSize:         t.ReadBufferSize,
	}
	if t.TLSClientConfig != nil {
		t2.TLSClientConfig = t.TLSClientConfig.Clone()
		// Candidate ALPN registration may append; do not share caller backing data.
		t2.TLSClientConfig.NextProtos = append([]string(nil), t.TLSClientConfig.NextProtos...)
	}
	if t.HTTP2 != nil {
		t2.HTTP2 = &http.HTTP2Config{}
		*t2.HTTP2 = *t.HTTP2
	}
	if t.Protocols != nil {
		t2.Protocols = &http.Protocols{}
		*t2.Protocols = *t.Protocols
	}

	t2.TLSNextProto = maps.Clone(t.TLSNextProto)
	return t2
}
