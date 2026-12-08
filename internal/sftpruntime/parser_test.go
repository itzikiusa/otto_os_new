package sftpruntime

import (
	"fmt"
	"strings"
	"testing"
)

func TestSourceQuoteRejectsControlsAndEscapes(t *testing.T) {
	for _, p := range []string{"foo\n!touch /tmp/PWNED", "a\rb", "a\tb", "a\x00b"} {
		if _, e := quoteChecked(p); e == nil {
			t.Fatal(p)
		}
	}
	for p, want := range map[string]string{"normal name": `"normal name"`, `a"b\c`: `"a\"b\\c"`, `/a/b c`: `"/a/b c"`} {
		got, e := quoteChecked(p)
		if e != nil || got != want {
			t.Fatal(p, got, want, e)
		}
	}
}
func TestSourceListingsPreserveExactNamesAndCap(t *testing.T) {
	out := "total 1\ndrwxr-xr-x 2 me staff 64 Jun 20 12:00 .\n"
	for i := 0; i < 50; i++ {
		out += fmt.Sprintf("-rw-r--r-- 1 me staff %d Jun 20 12:00 f%d\n", i, i)
	}
	v, cut := parseListing(out, 20)
	if len(v) != 20 || !cut || v[0].Name != "f0" || v[19].Name != "f19" {
		t.Fatal(v, cut)
	}
	v, cut = parseListing(out, 50)
	if len(v) != 50 || cut {
		t.Fatal(len(v), cut)
	}
	for _, name := range []string{"mydir@", "run.sh*", " leading", "trailing ", "a  b", "backup -> old"} {
		v, _ := parseListing("-rw-r--r--  1 me staff 64 Jun 20 12:00 "+name+"\n", 20)
		if len(v) != 1 || v[0].Name != name || v[0].SymlinkTarget != nil {
			t.Fatal(name, v)
		}
	}
}
func TestSourceListingMetadataAndNoise(t *testing.T) {
	v, _ := parseListing("sftp> ls\nls -la\ntotal 8\nnot-a-mode-string x\ndrwxr-xr-x 2 me staff 64 Jun 20 12:00 ..\n-rw-r--r-- 1 me staff 2048 Jun 20  2025 My Report Final (v2).pdf\nlrwxr-xr-x 1 me staff 11 Jun 20 12:00 current\n", 20)
	if len(v) != 3 || v[0].Kind != "dir" || v[0].Name != ".." || v[1].Name != "My Report Final (v2).pdf" || v[1].Size != 2048 || v[1].Mtime == nil || *v[1].Mtime != "Jun 20 2025" || v[2].Kind != "symlink" || v[2].SymlinkTarget != nil {
		t.Fatal(v)
	}
}
func TestSourcePWDAndProbeLiteral(t *testing.T) {
	for input, want := range map[string]string{"Remote working directory: /home/me\n": "/home/me", "/var/www\n": "/var/www", "sftp> pwd\nno path here": ""} {
		if got := parsePWD(input); got != want {
			t.Fatal(input, got)
		}
	}
	for input, want := range map[string]string{"-stage": `@ls -ln "./-stage"`, `/a/{b,c} [x]*?`: `@ls -ln "/a/\{b,c\} [x]*?"`, `/a/"x\y`: `@ls -ln "/a/\"x\\y"`} {
		got, e := fileProbeCommand(input)
		if e != nil || got != want {
			t.Fatal(input, got, want, e)
		}
	}
	for _, p := range []string{"", "a\n!command", strings.Repeat("a", 8192)} {
		if _, e := fileProbeCommand(p); e == nil {
			t.Fatal("accepted", len(p))
		}
	}
}
func TestSourceExactSizeRejectsAmbiguityAndDirectory(t *testing.T) {
	line := "-rw-r--r-- 1 1 1 42 Sep 13 10:00 /a  b/.stage"
	if got, ok := parseFileSize(line, "/a  b/.stage"); !ok || got != 42 {
		t.Fatal(got, ok)
	}
	for _, v := range [][2]string{{line, "/a b/.stage"}, {"-rw-r--r-- 1 1 1 42 Sep 13 10:00 /stage/child", "/stage"}, {"drwxr-xr-x 1 1 1 3 Sep 13 10:00 /stage", "/stage"}, {line + "\n" + line, "/a  b/.stage"}} {
		if _, ok := parseFileSize(v[0], v[1]); ok {
			t.Fatal(v)
		}
	}
	if got, ok := parseFileSize("-rw-r--r-- 1 1 1 42 Sep 13 10:00 /.stage", "//.stage"); !ok || got != 42 {
		t.Fatal(got, ok)
	}
}

func TestSourceListingCRLFAndSymlinkTargetPreservesRegularArrows(t *testing.T) {
	out := "-rw-r--r-- 1 me staff 12 Jun 20 12:00 backup -> old\r\n" +
		"lrwxr-xr-x 1 me staff 16 Jun 20 12:00 current -> /opt/releases/v2\r\n" +
		"lrwxr-xr-x 1 me staff 11 Jun 20 12:00 barelink\r\n"
	v, cut := parseListing(out, 20)
	if cut || len(v) != 3 {
		t.Fatalf("cut=%v len=%d v=%+v", cut, len(v), v)
	}
	if v[0].Name != "backup -> old" || v[0].SymlinkTarget != nil {
		t.Fatalf("regular file arrow corrupted: %+v", v[0])
	}
	if v[1].Kind != "symlink" || v[1].Name != "current" || v[1].SymlinkTarget == nil || *v[1].SymlinkTarget != "/opt/releases/v2" {
		t.Fatalf("symlink target not parsed cleanly: %+v", v[1])
	}
	if v[2].Kind != "symlink" || v[2].Name != "barelink" || v[2].SymlinkTarget != nil {
		t.Fatalf("bare symlink drifted: %+v", v[2])
	}
}

func TestSourceListingPreservesRawUTF8AndDecodesOpenSSHOctalEscapes(t *testing.T) {
	rawOut := "-rw-r--r-- 1 me staff 120 Jun 20 12:00 דוח-orders-2026.csv\n" +
		"-rw-r--r-- 1 me staff 84 Jun 20 12:00 تقرير_users.txt\n" +
		"-rw-r--r-- 1 me staff 55 Jun 20 12:00 café-résumé.txt\n" +
		"-rw-r--r-- 1 me staff 12 Jun 20 12:00 report -> v2.txt\n"
	rawEntries, cut := parseListing(rawOut, 20)
	if cut || len(rawEntries) != 4 {
		t.Fatalf("raw cut=%v len=%d entries=%+v", cut, len(rawEntries), rawEntries)
	}
	wantRaw := []string{
		"דוח-orders-2026.csv",
		"تقرير_users.txt",
		"café-résumé.txt",
		"report -> v2.txt",
	}
	for i, want := range wantRaw {
		if rawEntries[i].Name != want || rawEntries[i].SymlinkTarget != nil {
			t.Fatalf("raw[%d] = %+v, want name %q", i, rawEntries[i], want)
		}
	}

	octalOut := "-rw-r--r-- 1 me staff 120 Jun 20 12:00 \\327\\223\\327\\225\\327\\227-orders-2026.csv\n" +
		"-rw-r--r-- 1 me staff 84 Jun 20 12:00 \\330\\252\\331\\202\\330\\261\\331\\212\\330\\261_users.txt\n" +
		"-rw-r--r-- 1 me staff 55 Jun 20 12:00 caf\\303\\251-r\\303\\251sum\\303\\251.txt\n" +
		"-rw-r--r-- 1 me staff 12 Jun 20 12:00 report -> v2.txt\n" +
		"-rw-r--r-- 1 me staff 12 Jun 20 12:00 \\327\\223\\327\\225\\327\\2272026.csv\n" +
		"lrwxr-xr-x 1 me staff 16 Jun 20 12:00 \\327\\223\\327\\225\\327\\227 -> /tmp/caf\\303\\251.txt\n" +
		"-rw-r--r-- 1 me staff 9 Jun 20 12:00 foo\\bar.txt\n" +
		"-rw-r--r-- 1 me staff 9 Jun 20 12:00 literal\\123.txt\n" +
		"-rw-r--r-- 1 me staff 9 Jun 20 12:00 invalid\\377.bin\n" +
		"-rw-r--r-- 1 me staff 9 Jun 20 12:00 trailing\\\n"
	octalEntries, cut := parseListing(octalOut, 20)
	if cut || len(octalEntries) != 10 {
		t.Fatalf("octal cut=%v len=%d entries=%+v", cut, len(octalEntries), octalEntries)
	}
	wantOctal := []string{
		"דוח-orders-2026.csv",
		"تقرير_users.txt",
		"café-résumé.txt",
		"report -> v2.txt",
		"דוח2026.csv",
		"דוח",
		`foo\bar.txt`,
		`literal\123.txt`,
		`invalid\377.bin`,
		`trailing\`,
	}
	for i, want := range wantOctal {
		if octalEntries[i].Name != want {
			t.Fatalf("octal[%d].Name = %q, want %q", i, octalEntries[i].Name, want)
		}
	}
	if octalEntries[3].Kind != "file" || octalEntries[3].SymlinkTarget != nil {
		t.Fatalf("regular arrow file drifted: %+v", octalEntries[3])
	}
	if octalEntries[5].Kind != "symlink" || octalEntries[5].SymlinkTarget == nil || *octalEntries[5].SymlinkTarget != "/tmp/café.txt" {
		t.Fatalf("symlink octal target drifted: %+v", octalEntries[5])
	}
}

func TestSourcePWDAndFileSizeDecodeOpenSSHOctalUTF8(t *testing.T) {
	if got := parsePWD("Remote working directory: /home/caf\\303\\251\n"); got != "/home/café" {
		t.Fatalf("parsePWD octal = %q, want /home/café", got)
	}
	line := "-rw-r--r-- 1 1 1 512 Sep 13 10:00 /sftp-root/\\327\\223\\327\\225\\327\\227-orders-2026.csv"
	if got, ok := parseFileSize(line, "/sftp-root/דוח-orders-2026.csv"); !ok || got != 512 {
		t.Fatalf("parseFileSize octal = (%d, %v), want (512, true)", got, ok)
	}
}
