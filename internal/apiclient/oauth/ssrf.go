package oauth

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"otto/internal/netguard"
	"strconv"
	"strings"
)

const defaultDaemonPort uint16 = 7700

func isMetadataV4(ip netip.Addr) bool {
	b := ip.As4()
	return (b[0] == 169 && b[1] == 254) ||
		(b[0] == 100 && b[1] == 100 && b[2] == 100 && b[3] == 200) ||
		(b[0] == 192 && b[1] == 0 && b[2] == 0 && b[3] == 192)
}

func embeddedMetadataV4(ip netip.Addr) (netip.Addr, bool) {
	if ip.Is4In6() {
		return ip.Unmap(), true
	}
	b := ip.As16()
	zero := true
	for _, v := range b[:12] {
		if v != 0 {
			zero = false
			break
		}
	}
	if zero && !ip.IsUnspecified() && !ip.IsLoopback() {
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	}
	if b[0] == 0 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b {
		allZero := true
		for _, v := range b[4:12] {
			if v != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
		}
	}
	if b[0] == 0x20 && b[1] == 2 {
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	if b[0] == 0x20 && b[1] == 1 && b[2] == 0 && b[3] == 0 {
		return netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}), true
	}
	return netip.Addr{}, false
}

// isMetadataIP matches otto-netguard's cloud-metadata and link-local rules,
// which remain blocked even when a workspace enables api_client.allow_local.
func isMetadataIP(ip netip.Addr) bool {
	if ip.Is4() {
		return isMetadataV4(ip)
	}
	if !ip.Is6() {
		return true
	}
	if embedded, ok := embeddedMetadataV4(ip); ok && isMetadataV4(embedded) {
		return true
	}
	b := ip.As16()
	s0 := binary.BigEndian.Uint16(b[:2])
	if s0&0xffc0 == 0xfe80 {
		return true
	}
	return ip == netip.AddrFrom16([16]byte{0xfd, 0x00, 0x0e, 0xc2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x02, 0x54})
}

func urlPort(u *url.URL) (uint16, error) {
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return 0, errors.New("invalid url port: " + p)
		}
		return uint16(n), nil
	}
	if u.Scheme == "https" {
		return 443, nil
	}
	return 80, nil
}

func (s *Service) isDaemonPort(port uint16) bool {
	if port == defaultDaemonPort {
		return true
	}
	if raw := strings.TrimSpace(os.Getenv("OTTO_PORT")); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 16); err == nil && uint16(n) == port {
			return true
		}
	}
	if s != nil && s.baseURL != "" {
		if u, err := netguard.ParseURL(s.baseURL); err == nil {
			if p, err := urlPort(u); err == nil && p == port {
				return true
			}
		}
	}
	return false
}

func (s *Service) isBlockedTokenIP(ip netip.Addr, port uint16, local bool) bool {
	if !local {
		return netguard.IsBlockedIP(ip)
	}
	return isMetadataIP(ip) || (s.isDaemonPort(port) && netguard.IsBlockedIP(ip))
}

func (s *Service) checkTokenURLSchemeAndLiteral(raw string, local bool) (*url.URL, uint16, error) {
	u, err := netguard.ParseURL(raw)
	if err != nil {
		return nil, 0, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, 0, errors.New("blocked url scheme: " + u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, 0, errors.New("url has no host")
	}
	port, err := urlPort(u)
	if err != nil {
		return nil, 0, err
	}
	if local {
		ip, ipErr := netip.ParseAddr(host)
		if s.isDaemonPort(port) && (ipErr != nil || netguard.IsBlockedIP(ip)) {
			return nil, 0, errors.New("blocked address " + host + ":" + strconv.Itoa(int(port)) + ": port " + strconv.Itoa(int(port)) + " is Otto's own daemon, always blocked (SSRF guard)")
		}
		if ipErr == nil && isMetadataIP(ip) {
			return nil, 0, errors.New("blocked address " + ip.String() + ": cloud-metadata and link-local addresses are always blocked (SSRF guard)")
		}
	}
	return u, port, nil
}

func (s *Service) resolveAllowLocalToken(ctx context.Context, u *url.URL, port uint16) ([]netip.Addr, error) {
	host := u.Hostname()
	addrs, err := s.lookup(ctx, host)
	if err != nil {
		return nil, errors.New("dns resolution failed for " + host + ": " + err.Error())
	}
	if len(addrs) == 0 {
		return nil, errors.New("host " + host + " did not resolve")
	}
	for _, ip := range addrs {
		if s.isBlockedTokenIP(ip, port, true) {
			return nil, errors.New("blocked address " + ip.String() + " for host " + host + ": cloud-metadata addresses and Otto's own daemon are always blocked (SSRF guard)")
		}
	}
	return addrs, nil
}

// oauthScrubValues returns raw and application/x-www-form-urlencoded forms of
// every secret (>= 4 bytes) so echoed error bodies cannot leak encoded secrets.
func oauthScrubValues(values ...string) []string {
	out := make([]string, 0, len(values)*2)
	for _, value := range values {
		if len(value) < 4 {
			continue
		}
		out = append(out, value)
		if encoded := formEncode(value); encoded != value {
			out = append(out, encoded)
		}
	}
	return out
}
