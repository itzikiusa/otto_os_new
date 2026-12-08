package sharemanagement

import (
	"encoding/json"
	"net"
	"testing"
)

func shareString(s string) *string { return &s }
func TestSourceOriginIsRemoteRejectsLoopbackAndEmpty(t *testing.T) {
	for _, s := range []string{"", "http://127.0.0.1:7700", "http://localhost:5173", "http://[::1]:7700", "https://0.0.0.0:7701", "http://app.localhost"} {
		if OriginIsRemote(s) {
			t.Errorf("%q must not count as remote", s)
		}
	}
	for _, s := range []string{"https://otto.example.com", "https://192.168.1.20:7700", "https://[fe80::1]:7700", "otto.example.com"} {
		if !OriginIsRemote(s) {
			t.Errorf("%q must count as remote", s)
		}
	}
}
func TestSourceConfiguredDomainWinsAndIsTrimmed(t *testing.T) {
	o := ResolveShareOrigin(shareString(" https://otto.example.com/ "), "http://127.0.0.1:7700", shareString("https://192.168.1.20:7700"))
	if o.Origin != "https://otto.example.com" || !o.ReachableRemotely {
		t.Fatal(o)
	}
}
func TestSourceLoopbackHostFallsBackToLANListener(t *testing.T) {
	o := ResolveShareOrigin(shareString("   "), "http://127.0.0.1:7700", shareString("https://192.168.1.20:7700"))
	if o.Origin != "https://192.168.1.20:7700" || !o.ReachableRemotely {
		t.Fatal(o)
	}
}
func TestSourceLoopbackHostWithoutListenerIsFlaggedUnreachable(t *testing.T) {
	o := ResolveShareOrigin(nil, "http://127.0.0.1:7700", nil)
	if o.Origin != "http://127.0.0.1:7700" || o.ReachableRemotely {
		t.Fatal(o)
	}
	if ResolveShareOrigin(nil, "", nil).ReachableRemotely {
		t.Fatal("empty remote")
	}
}
func TestSourceRemoteHostIsKeptOverLANListener(t *testing.T) {
	o := ResolveShareOrigin(nil, "https://192.168.1.30:7700", shareString("https://10.0.0.2:7700"))
	if o.Origin != "https://192.168.1.30:7700" || !o.ReachableRemotely {
		t.Fatal(o)
	}
}
func TestSourceLANListenerOriginRequiresABoundListener(t *testing.T) {
	p := uint16(7701)
	ip := net.ParseIP("192.168.1.20")
	if LANListenerOrigin(nil, ip) != nil || LANListenerOrigin(&p, nil) != nil {
		t.Fatal("invented listener")
	}
	if o := LANListenerOrigin(&p, ip); o == nil || *o != "https://192.168.1.20:7701" {
		t.Fatal(o)
	}
	p = 7700
	if o := LANListenerOrigin(&p, net.ParseIP("fe80::1")); o == nil || *o != "https://[fe80::1]:7700" {
		t.Fatal(o)
	}
}
func TestSourceOriginReachSeparatesLANFromRemote(t *testing.T) {
	for _, s := range []string{"http://127.0.0.1:7700", "", "http://localhost:7700", "http://[::1]:7700"} {
		if OriginReach(s) != Local {
			t.Errorf("local %q", s)
		}
	}
	for _, s := range []string{"https://192.168.1.20:7700", "https://10.0.0.2:7700", "https://172.16.4.1:7700", "https://169.254.3.3:7700", "https://[fe80::1]:7700", "https://[fd12:3456::1]:7700", "https://my-mac.local:7700"} {
		if OriginReach(s) != LAN {
			t.Errorf("LAN %q", s)
		}
	}
	for _, s := range []string{"https://otto.example.com", "https://203.0.113.9:7700", "https://[2001:db8::1]"} {
		if OriginReach(s) != Remote {
			t.Errorf("remote %q", s)
		}
	}
}
func TestSourceEmailedSharesRefuseLANUnlessADomainIsConfigured(t *testing.T) {
	lan := ResolveShareOrigin(nil, "http://127.0.0.1:7700", shareString("https://192.168.1.20:7700"))
	if lan.Reach != LAN || !lan.ReachableRemotely || lan.Emailable() {
		t.Fatal(lan)
	}
	if ResolveShareOrigin(nil, "http://127.0.0.1:7700", nil).Emailable() {
		t.Fatal("local email")
	}
	public := ResolveShareOrigin(shareString("https://otto.example.com"), "http://127.0.0.1:7700", nil)
	if public.Reach != Remote || !public.Emailable() {
		t.Fatal(public)
	}
	configured := ResolveShareOrigin(shareString("https://192.168.1.20:7700"), "http://127.0.0.1:7700", nil)
	if configured.Reach != LAN || !configured.Emailable() {
		t.Fatal(configured)
	}
}
func TestSourceShareDTOBoundary(t *testing.T) {
	for _, raw := range []string{`{"role":"viewer"}`, `["editor",null," label ",null,3600]`, `["viewer"]`, `{"role":"admin","ignored":"\ud800"}`} {
		var v CreateShareRequest
		if e := json.Unmarshal([]byte(raw), &v); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{`{}`, `{"role":null}`, `{"role":"viewer","role":"editor"}`, `{"role":"viewer","ttl_secs":1.0}`, `{"role":"\ud800"}`, `{"role":"viewer","duration_secs":9223372036854775808}`} {
		var v CreateShareRequest
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	var v CreateShareRequest
	if e := json.Unmarshal([]byte(`{"role":"viewer","ttl_secs":null}`), &v); e != nil || v.TTLSeconds != nil {
		t.Fatal(v, e)
	}
}

func TestSourceHeaderValueVisibleASCIIAndHostSchemeQuirks(t *testing.T) {
	for _, v := range []struct{ host, origin string }{{"", ""}, {"localhost.attacker", "http://localhost.attacker"}, {"LOCALHOST:7700", "https://LOCALHOST:7700"}, {"\tlocalhost:7700", "https://\tlocalhost:7700"}, {"host\u0080", ""}, {"host\n", ""}, {"127.example", "http://127.example"}} {
		if got := OriginFromHost(v.host); got != v.origin {
			t.Errorf("%q: got%q want%q", v.host, got, v.origin)
		}
	}
}

func TestSourceIPAddrParserDoesNotAcceptIPv6ZoneIdentifiers(t *testing.T) {
	// Rust core::net::parser::read_ip_addr ends after the address. Scope IDs
	// belong only to read_socket_addr_v6, unlike Go netip.ParseAddr's zones.
	for _, origin := range []string{"https://[::1%lo0]:7700", "https://[fe80::1%en0]:7700"} {
		if !OriginIsRemote(origin) || OriginReach(origin) != Remote {
			t.Errorf("source treats non-IP hostname as remote: %s", origin)
		}
	}
}
