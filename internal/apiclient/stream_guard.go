package apiclient

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"otto/internal/netguard"
	"strconv"
	"strings"
)

const defaultStreamDaemonPort uint16 = 7700

var (
	streamAWSIMDSv6         = netip.MustParseAddr("fd00:ec2::254")
	streamMetadataHostnames = []string{
		"metadata.google.internal",
		"metadata.goog",
		"metadata",
		"instance-data",
		"instance-data.ec2.internal",
		"metadata.tencentyun.com",
	}
)

func isStreamDaemonPort(port uint16) bool {
	if port == defaultStreamDaemonPort {
		return true
	}
	if raw := strings.TrimSpace(os.Getenv("OTTO_PORT")); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 16); err == nil && uint16(n) == port {
			return true
		}
	}
	return false
}

func isStreamMetadataHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	for _, name := range streamMetadataHostnames {
		if strings.EqualFold(host, name) {
			return true
		}
	}
	return false
}

func isStreamMetadataV4(ip netip.Addr) bool {
	b := ip.As4()
	return (b[0] == 169 && b[1] == 254) ||
		(b[0] == 100 && b[1] == 100 && b[2] == 100 && b[3] == 200) ||
		(b[0] == 192 && b[1] == 0 && b[2] == 0 && b[3] == 192)
}

func streamEmbeddedV4(ip netip.Addr) (netip.Addr, bool) {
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
		return netip.AddrFrom4([4]byte(b[12:16])), true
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
			return netip.AddrFrom4([4]byte(b[12:16])), true
		}
	}
	if b[0] == 0x20 && b[1] == 2 {
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	if b[0] == 0x20 && b[1] == 1 && b[2] == 0 && b[3] == 0 {
		return netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}), true
	}
	return netip.Addr{}, false
}

func isStreamMetadataIP(ip netip.Addr) bool {
	if ip.Is4() {
		return isStreamMetadataV4(ip)
	}
	if !ip.Is6() {
		return true
	}
	if embedded, ok := streamEmbeddedV4(ip); ok && isStreamMetadataV4(embedded) {
		return true
	}
	b := ip.As16()
	s0 := binary.BigEndian.Uint16(b[:2])
	return s0&0xffc0 == 0xfe80 || ip == streamAWSIMDSv6
}

func streamURLPort(scheme, rawPort string) (uint16, error) {
	port := uint16(80)
	if scheme == "https" || scheme == "wss" {
		port = 443
	}
	if rawPort != "" {
		n, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil {
			return 0, fmt.Errorf("invalid url port: %s", rawPort)
		}
		port = uint16(n)
	}
	return port, nil
}

func precheckStreamAllowLocal(raw string, wsOnly bool) error {
	u, err := netguard.ParseURL(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if wsOnly {
		if scheme != "ws" && scheme != "wss" {
			return fmt.Errorf("blocked url scheme: %s", u.Scheme)
		}
	} else if scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss" {
		return fmt.Errorf("blocked url scheme: %s", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("url has no host")
	}
	port, err := streamURLPort(scheme, u.Port())
	if err != nil {
		return err
	}
	if isStreamMetadataHostname(host) {
		return fmt.Errorf("blocked host %s: cloud-metadata addresses are always blocked (SSRF guard)", host)
	}
	ip, ipErr := netip.ParseAddr(host)
	if isStreamDaemonPort(port) && (ipErr != nil || netguard.IsBlockedIP(ip)) {
		return fmt.Errorf("blocked address %s:%d: port %d is Otto's own daemon, always blocked (SSRF guard)", host, port, port)
	}
	if ipErr == nil && isStreamMetadataIP(ip) {
		return fmt.Errorf("blocked address %s: cloud-metadata and link-local addresses are always blocked (SSRF guard)", ip)
	}
	return nil
}

func precheckStreamTunnelled(raw string) error {
	u, err := netguard.ParseURL(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss" {
		return fmt.Errorf("blocked url scheme: %s", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("url has no host")
	}
	if isStreamMetadataHostname(host) {
		return fmt.Errorf("blocked host %s: cloud-metadata addresses are always blocked (SSRF guard)", host)
	}
	if ip, err := netip.ParseAddr(host); err == nil && isStreamMetadataIP(ip) {
		return fmt.Errorf("blocked address %s: cloud-metadata and link-local addresses are always blocked (SSRF guard)", ip)
	}
	return nil
}

func checkAllowLocalStreamAddr(host string, ip netip.Addr, port uint16) error {
	if isStreamMetadataIP(ip) {
		return fmt.Errorf("blocked address %s for host %s: cloud-metadata and link-local addresses are always blocked (SSRF guard)", ip, host)
	}
	if isStreamDaemonPort(port) && netguard.IsBlockedIP(ip) {
		return fmt.Errorf("blocked address %s:%d for host %s: port %d is Otto's own daemon, always blocked (SSRF guard)", ip, port, host, port)
	}
	return nil
}
