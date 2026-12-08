package sourcetemp

import (
	"strings"
	"testing"
)

func stringPointer(s string) *string { return &s }
func TestSourceTMPDIRPresenceUTF8AndRawPathRules(t *testing.T) {
	bad := "raw-" + string([]byte{0xff}) + "/../"
	for _, c := range []struct {
		name                     string
		raw                      *string
		fallback, standard, utf8 string
	}{{"absent", nil, "/private/native-user-temp/", "/private/native-user-temp/", "/tmp"}, {"empty", stringPointer(""), "/native", "", ""}, {"raw", stringPointer(" relative/../raw// "), "/native", " relative/../raw// ", " relative/../raw// "}, {"unicode", stringPointer("/💡/../"), "/native", "/💡/../", "/💡/../"}, {"invalidutf8", &bad, "/native", bad, "/tmp"}, {"rawnativefallback", nil, bad, bad, "/tmp"}} {
		t.Run(c.name, func(t *testing.T) {
			got := FromCapturedTMPDIR(c.raw, c.fallback)
			if got.Standard != c.standard || got.UTF8 != c.utf8 {
				t.Fatalf("got%+v standard=%q utf8=%q", got, c.standard, c.utf8)
			}
		})
	}
}
func TestCapturedPresentTMPDIRDoesNotNeedNativeFallback(t *testing.T) {
	for _, v := range []string{"", "relative/../root//", string([]byte{0xff})} {
		r, e := CaptureFromTMPDIR(&v)
		if e != nil || r.Standard != v {
			t.Fatal(r, e)
		}
		want := v
		if v == string([]byte{0xff}) {
			want = "/tmp"
		}
		if r.UTF8 != want {
			t.Fatal(r)
		}
	}
}
func TestSourceConfstrSizeHintGrowthAndRawBytes(t *testing.T) {
	want := strings.Repeat("x", 98) + string([]byte{0xff})
	sizes := []int{}
	got := confstrDefault(func(buf []byte) uint64 {
		sizes = append(sizes, len(buf))
		if len(buf) >= len(want)+1 {
			copy(buf, want)
			buf[len(want)] = 0
		}
		return uint64(len(want) + 1)
	})
	if got != want || len(sizes) != 2 || sizes[0] != 64 || sizes[1] < 100 {
		t.Fatal(got, sizes)
	}
	if got = confstrDefault(func([]byte) uint64 { return 0 }); got != "/tmp" {
		t.Fatal(got)
	}
	if got = confstrDefault(func(buf []byte) uint64 { buf[0] = 0; return 1 }); got != "" {
		t.Fatal(got)
	}
}
func TestSourceConfstrRequiresNULTerminator(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("source contract violation was hidden")
		}
	}()
	confstrDefault(func(buf []byte) uint64 { buf[0] = 'x'; return 1 })
}
