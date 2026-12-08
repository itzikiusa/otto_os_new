package browserlive

import (
	"os"
	"otto/internal/orderedjson"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func launchSourceSpec(build ChromeBuild, headed bool) LaunchSpec {
	return LaunchSpec{Binary: "/x/chrome", Build: build, Headed: headed, UserDataDir: "/data/browser/profiles/w/u/p", Viewport: DefaultViewport(), ExtraArgs: []string{"--proxy-server=socks5://127.0.0.1:9"}, LogPath: "/tmp/x.log"}
}
func TestSourceChromePipeArgs(t *testing.T) {
	a := ChromeArgs(launchSourceSpec(Chrome, false))
	yes(t, slices.Contains(a, "--remote-debugging-pipe"))
	for _, x := range a {
		yes(t, !strings.HasPrefix(x, "--remote-debugging-port"))
		yes(t, !strings.HasPrefix(x, "--remote-debugging-address"))
		yes(t, x != "--no-sandbox" && x != "--disable-web-security")
	}
	yes(t, slices.Contains(a, "--user-data-dir=/data/browser/profiles/w/u/p"))
	yes(t, slices.Contains(a, "--use-mock-keychain"))
	yes(t, slices.ContainsFunc(a, func(x string) bool { return strings.HasPrefix(x, "--proxy-server=socks5://127.0.0.1:") }))
	eq(t, a[len(a)-1], "about:blank")
}
func TestSourceChromeHeadlessByBuild(t *testing.T) {
	yes(t, slices.Contains(ChromeArgs(launchSourceSpec(Chrome, false)), "--headless=new"))
	for _, s := range []LaunchSpec{launchSourceSpec(Chrome, true), launchSourceSpec(ChromeHeadlessShell, false)} {
		for _, x := range ChromeArgs(s) {
			yes(t, !strings.HasPrefix(x, "--headless"))
		}
	}
}
func TestSourceChromeClampedWindow(t *testing.T) {
	s := launchSourceSpec(Chrome, false)
	s.Viewport = Viewport{Width: 99999, Height: 700, DeviceScaleFactor: 2}
	yes(t, slices.Contains(ChromeArgs(s), "--window-size=3840,700"))
}
func TestSourceProfileJarScope(t *testing.T) {
	eq(t, ProcessKeyForProfile("w1", "u1", EphemeralProfile), ProcessKey{Ephemeral: true})
	a := ProcessKeyForProfile("w1", "u1", "work")
	b := ProcessKeyForProfile("w1", "u2", "work")
	c := ProcessKeyForProfile("w2", "u1", "work")
	yes(t, a.UserDataDir("/data") != b.UserDataDir("/data"))
	yes(t, a.UserDataDir("/data") != c.UserDataDir("/data"))
	eq(t, a.UserDataDir("/data"), "/data/browser/profiles/w1/u1/work")
	evil := ProcessKeyForProfile("../..", "..", "x")
	yes(t, strings.HasPrefix(evil.UserDataDir("/data"), "/data/browser/profiles/"))
	yes(t, !strings.Contains(evil.UserDataDir("/data"), ".."))
	yes(t, a.DownloadsDir("/data") != b.DownloadsDir("/data"))
}
func TestSourceDownloadBehavior(t *testing.T) {
	d := t.TempDir()
	v := DownloadBehavior(DownloadBlock, d, nil)
	x, _ := v.Get("behavior")
	eq(t, x, "deny")
	q := filepath.Join(d, "q")
	v = DownloadBehavior(DownloadQuarantine, q, sp("CTX"))
	x, _ = v.Get("behavior")
	eq(t, x, "allowAndName")
	x, _ = v.Get("browserContextId")
	eq(t, x, "CTX")
	m, e := os.Stat(q)
	eq(t, e, nil)
	yes(t, m.IsDir())
	eq(t, m.Mode().Perm(), os.FileMode(0700))
}
func TestSourceDisplaySafeFilenames(t *testing.T) {
	eq(t, SanitizeFilename("../../etc/passwd"), "_.._etc_passwd")
	eq(t, SanitizeFilename("a\x00b\nc.pdf"), "abc.pdf")
	eq(t, SanitizeFilename("..."), "download")
	eq(t, SanitizeFilename(""), "download")
}
func TestExtraAllProcessPaths(t *testing.T) {
	e := ProcessKeyForProfile("ignored", "ignored", EphemeralProfile)
	eq(t, e.UserDataDir("x//../y/"), "x//../y/browser/ephemeral-udd")
	eq(t, e.DownloadsDir("/d"), "/d/browser/downloads/ephemeral/_default")
	eq(t, e.LogName(), "chrome-ephemeral.log")
	p := ProcessKeyForProfile("w", "u", "p")
	eq(t, p.DownloadsDir("/d"), "/d/browser/downloads/w/u/p")
	eq(t, p.LogName(), "chrome-w-u-p.log")
	eq(t, EphemeralDownloadsDir("/d", "../x", "u/a"), "/d/browser/downloads/ephemeral/___x/u_a")
	yes(t, IsWebURL("https://example.com"))
	yes(t, !IsWebURL("HTTPS://example.com"))
	eq(t, SanitizeFilename(strings.Repeat("界", 205)), strings.Repeat("界", 200))
	b, e2 := orderedjson.Marshal(DownloadBehavior(DownloadBlock, "unused", nil))
	eq(t, e2, nil)
	eq(t, string(b), `{"behavior":"deny","eventsEnabled":true}`)
}
func TestExtraDownloadParentsUseSourceMkdirPermissions(t *testing.T) {
	d := t.TempDir()
	control := filepath.Join(d, "control")
	eq(t, os.Mkdir(control, 0777), nil)
	expected, e := os.Stat(control)
	eq(t, e, nil)
	p := filepath.Join(d, "parent")
	DownloadBehavior(DownloadQuarantine, filepath.Join(p, "leaf"), nil)
	actual, e := os.Stat(p)
	eq(t, e, nil)
	eq(t, actual.Mode().Perm(), expected.Mode().Perm())
}
