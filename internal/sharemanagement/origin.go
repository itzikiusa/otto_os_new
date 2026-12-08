// Package sharemanagement implements the source share-management and derived
// security surfaces against borrowed daemon state and transport facts.
package sharemanagement

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type Reach string

const (
	Local  Reach = "local"
	LAN    Reach = "lan"
	Remote Reach = "remote"
)

type ShareOrigin struct {
	Origin            string
	ReachableRemotely bool
	Reach             Reach
	Configured        bool
}

func originHost(origin string) string {
	rest := origin
	if _, after, ok := strings.Cut(origin, "://"); ok {
		rest = after
	}
	end := strings.IndexAny(rest, "/#?")
	if end >= 0 {
		rest = rest[:end]
	}
	if v6, ok := strings.CutPrefix(rest, "["); ok {
		host, _, _ := strings.Cut(v6, "]")
		return host
	}
	host, _, _ := strings.Cut(rest, ":")
	return host
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
func OriginIsRemote(origin string) bool {
	host := asciiLower(strings.TrimSpace(originHost(origin)))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	ip, e := netip.ParseAddr(host)
	if e != nil || ip.Zone() != "" {
		return true
	}
	return !ip.IsLoopback() && !ip.IsUnspecified()
}
func OriginReach(origin string) Reach {
	if !OriginIsRemote(origin) {
		return Local
	}
	host := asciiLower(strings.TrimSpace(originHost(origin)))
	if strings.HasSuffix(host, ".local") {
		return LAN
	}
	if ip, e := netip.ParseAddr(host); e == nil && ip.Zone() == "" {
		if ip.Is4() {
			if ip.IsPrivate() || ip.IsLinkLocalUnicast() {
				return LAN
			}
		} else {
			bits := ip.As16()
			first := uint16(bits[0])<<8 | uint16(bits[1])
			if first&0xffc0 == 0xfe80 || first&0xfe00 == 0xfc00 {
				return LAN
			}
		}
	}
	return Remote
}
func ResolveShareOrigin(configured *string, host string, lan *string) ShareOrigin {
	origin := host
	chosen := false
	if configured != nil {
		value := strings.TrimRight(strings.TrimSpace(*configured), "/")
		if value != "" {
			origin = value
			chosen = true
		}
	}
	if !chosen && !OriginIsRemote(host) && lan != nil {
		origin = *lan
	}
	reach := OriginReach(origin)
	return ShareOrigin{origin, reach != Local, reach, chosen}
}
func (o ShareOrigin) Emailable() bool { return o.Reach == Remote || (o.Configured && o.Reach != Local) }
func LANListenerOrigin(port *uint16, ip net.IP) *string {
	if port == nil || ip == nil {
		return nil
	}
	host := ip.String()
	if ip.To4() == nil {
		host = "[" + host + "]"
	}
	value := "https://" + host + ":" + strconv.FormatUint(uint64(*port), 10)
	return &value
}

// OriginFromHost mirrors the source raw HeaderValue to_str and prefix checks.
// It deliberately does not reinterpret forwarded headers or validate a URL.
func OriginFromHost(host string) string {
	if host == "" {
		return ""
	}
	for _, c := range []byte(host) {
		if c != '\t' && (c < 0x20 || c > 0x7e) {
			return ""
		}
	}
	scheme := "https"
	if strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "[::1]") {
		scheme = "http"
	}
	return scheme + "://" + host
}

// TransportView is an actual per-application serving fact, never saved settings.
type TransportView interface{ LivePort() (uint16, bool) }

// PrimaryLANIP selects the source OS route without sending a UDP packet. Only
// the host invokes it for a local Host with an actual serving LAN listener.
// Tests inject a fixed address and never run this external route selection.
func PrimaryLANIP() net.IP {
	socket, e := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4zero}, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9})
	if e != nil {
		return nil
	}
	defer socket.Close()
	address, ok := socket.LocalAddr().(*net.UDPAddr)
	if !ok || address.IP.IsLoopback() || address.IP.IsUnspecified() {
		return nil
	}
	return append(net.IP(nil), address.IP...)
}
