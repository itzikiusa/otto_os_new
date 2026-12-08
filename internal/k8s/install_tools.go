package k8s

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/user"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"time"
)

// Nil locator fields select source OS defaults. Explicit empty SystemBins and
// an explicit Path/Home isolate fixture discovery from installed user tools.
type ToolLocator struct {
	Path       *string
	Home       *string
	SystemBins []string
}

func (l ToolLocator) Which(name string) *string {
	path := l.Path
	if path == nil {
		v, ok := os.LookupEnv("PATH")
		if !ok {
			return nil
		}
		path = &v
	}
	for _, dir := range strings.Split(*path, string(os.PathListSeparator)) {
		p := filepath.Join(dir, name)
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
			return &p
		}
	}
	return nil
}
func (l ToolLocator) LocateName(name, dataDir string) *string {
	if p := l.Which(name); p != nil {
		return p
	}
	bins := l.SystemBins
	if bins == nil {
		bins = []string{"/opt/homebrew/bin", "/usr/local/bin"}
	}
	candidates := []string{}
	for _, bin := range bins {
		candidates = append(candidates, filepath.Join(bin, name))
	}
	home := l.Home
	if home == nil {
		if h, e := os.UserHomeDir(); e == nil {
			home = &h
		} else if u, e := user.Current(); e == nil {
			home = &u.HomeDir
		}
	}
	if home != nil {
		candidates = append(candidates, filepath.Join(*home, ".local", "bin", name))
	}
	candidates = append(candidates, filepath.Join(dataDir, "bin", name))
	for _, p := range candidates {
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
			return &p
		}
	}
	return nil
}
func (l ToolLocator) Locate(tool Tool, dataDir string) *string {
	return l.LocateName(string(tool), dataDir)
}
func ParseKubectlClientVersion(stdout string) *string {
	v, e := ParseJSON(strings.TrimSpace(stdout))
	if e != nil {
		return nil
	}
	return stringAt(v, "/clientVersion/gitVersion")
}
func ParseK9sVersion(stdout string) *string {
	for _, line := range strings.Split(stdout, "\n") {
		t := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(t, "Version"); ok {
			v := strings.TrimSpace(strings.TrimLeft(rest, ": \t"))
			if v != "" {
				return &v
			}
		}
	}
	first := FirstMeaningfulLine(stdout)
	if strings.HasPrefix(first, "v") && len(first) < 32 {
		return &first
	}
	return nil
}
func (i *Installer) verify(ctx context.Context, tool Tool, path string) *string {
	args := []string{"version", "--client", "-o", "json"}
	if tool == K9sTool {
		args = []string{"version", "-s"}
	}
	out, e := i.options.Executor.Execute(ctx, Invocation{Program: path, Args: args, Timeout: 15 * time.Second})
	if e != nil || out.Status != 0 {
		return nil
	}
	var version *string
	if tool == KubectlTool {
		version = ParseKubectlClientVersion(out.Stdout)
	} else {
		version = ParseK9sVersion(out.Stdout)
	}
	if version == nil {
		v := "unknown"
		version = &v
	}
	return version
}
func (i *Installer) ToolStatus(ctx context.Context, tool Tool, dataDir string) ToolStatus {
	p := i.options.Locator.Locate(tool, dataDir)
	if p == nil {
		return ToolStatus{}
	}
	v := i.verify(ctx, tool, *p)
	return ToolStatus{Installed: v != nil, Version: v, Path: p}
}
func VerifySHA256(path, sums string, file *string) error {
	expected := ""
	if file == nil {
		parts := strings.Fields(sums)
		if len(parts) > 0 {
			expected = parts[0]
		}
	} else {
		for _, line := range strings.Split(sums, "\n") {
			parts := strings.Fields(line)
			if len(parts) > 1 && strings.TrimLeft(parts[1], "*") == *file {
				expected = parts[0]
				break
			}
		}
	}
	expected = asciiLower(expected)
	decoded, e := hex.DecodeString(expected)
	if e != nil || len(decoded) != 32 || len(expected) != 64 {
		return fmt.Errorf("no usable sha256 published for the download")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return fmt.Errorf("read %s: %w", path, e)
	}
	sum := sha256.Sum256(raw)
	actual := hex.EncodeToString(sum[:])
	if expected != actual {
		return fmt.Errorf("sha256 mismatch for %s (expected %s, got %s) — refusing to install", path, expected, actual)
	}
	return nil
}
func installFile(src, dest string) error {
	if info, e := os.Stat(src); e != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("download did not produce %s", src)
	}
	if e := os.Rename(src, dest); e != nil {
		in, e := os.Open(src)
		if e != nil {
			return fmt.Errorf("install %s: %w", dest, e)
		}
		defer in.Close()
		out, e := os.Create(dest)
		if e != nil {
			return fmt.Errorf("install %s: %w", dest, e)
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return fmt.Errorf("install %s: %w", dest, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("install %s: %w", dest, closeErr)
		}
	}
	if e := os.Chmod(dest, 0755); e != nil {
		return fmt.Errorf("chmod %s: %w", dest, e)
	}
	return nil
}
func (i *Installer) runChecked(ctx context.Context, program string, args []string, timeout time.Duration) (CLIOutput, error) {
	out, e := i.options.Executor.Execute(ctx, Invocation{Program: program, Args: args, Timeout: timeout})
	if e != nil {
		return CLIOutput{}, e
	}
	if out.Status != 0 {
		return CLIOutput{}, ClassifyFailure(program, out.Stderr)
	}
	return out, nil
}
func (i *Installer) runLogged(ctx context.Context, tool Tool, program string, args []string, timeout time.Duration) error {
	env := [][2]string{{"HOMEBREW_NO_AUTO_UPDATE", "1"}, {"HOMEBREW_NO_INSTALL_CLEANUP", "1"}, {"NONINTERACTIVE", "1"}}
	out, e := i.options.Executor.Execute(ctx, Invocation{Program: program, Args: args, Env: env, Timeout: timeout})
	if e != nil {
		return e
	}
	for _, text := range []string{out.Stdout, out.Stderr} {
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) != "" {
				i.appendLog(tool, line)
			}
		}
	}
	if out.Status != 0 {
		return fmt.Errorf("%s exited with status %d", program, out.Status)
	}
	return nil
}
func (i *Installer) install(ctx context.Context, tool Tool, dataDir string) (string, error) {
	if p := i.options.Locator.Locate(tool, dataDir); p != nil {
		if i.verify(ctx, tool, *p) != nil {
			i.appendLog(tool, fmt.Sprintf("%s already present at %s", tool, *p))
			return *p, nil
		}
	}
	if i.options.Locator.Which("brew") != nil {
		i.appendLog(tool, "$ brew install "+string(tool))
		e := i.runLogged(ctx, tool, "brew", []string{"install", string(tool)}, 900*time.Second)
		if e == nil {
			if p := i.options.Locator.Locate(tool, dataDir); p != nil && i.verify(ctx, tool, *p) != nil {
				return *p, nil
			}
			i.appendLog(tool, "brew finished but the binary is not runnable; falling back to direct download")
		} else {
			i.appendLog(tool, fmt.Sprintf("brew failed (%v); falling back to direct download", e))
		}
	}
	return i.directDownload(ctx, tool, dataDir)
}
func (i *Installer) fetchText(ctx context.Context, url string) (string, error) {
	out, e := i.runChecked(ctx, "curl", []string{"-fsSL", url}, 60*time.Second)
	if e != nil {
		return "", fmt.Errorf("could not fetch checksum %s: %w", url, e)
	}
	return out.Stdout, nil
}
func (i *Installer) directDownload(ctx context.Context, tool Tool, dataDir string) (string, error) {
	bin := filepath.Join(dataDir, "bin")
	if e := os.MkdirAll(bin, 0777); e != nil {
		return "", fmt.Errorf("create %s: %w", bin, e)
	}
	tmp := filepath.Join(bin, ".dl-"+core.NewID())
	if e := os.MkdirAll(tmp, 0777); e != nil {
		return "", fmt.Errorf("create %s: %w", tmp, e)
	}
	defer os.RemoveAll(tmp)
	arch := DownloadArch(i.options.Arch)
	dest := filepath.Join(bin, string(tool))
	switch tool {
	case KubectlTool:
		i.appendLog(tool, "$ curl -fsSL https://dl.k8s.io/release/stable.txt")
		out, e := i.runChecked(ctx, "curl", []string{"-fsSL", "https://dl.k8s.io/release/stable.txt"}, 60*time.Second)
		if e != nil {
			return "", e
		}
		stable := strings.TrimSpace(out.Stdout)
		if stable == "" || !strings.HasPrefix(stable, "v") {
			return "", fmt.Errorf("unexpected stable version marker %q", stable)
		}
		url := "https://dl.k8s.io/release/" + stable + "/bin/darwin/" + arch + "/kubectl"
		path := filepath.Join(tmp, "kubectl")
		i.appendLog(tool, fmt.Sprintf("$ curl -fsSL -o %s %s", path, url))
		if e = i.runLogged(ctx, tool, "curl", []string{"-fsSL", "-o", path, url}, 600*time.Second); e != nil {
			return "", e
		}
		sums, e := i.fetchText(ctx, url+".sha256")
		if e != nil {
			return "", e
		}
		i.appendLog(tool, "verifying sha256")
		if e = VerifySHA256(path, sums, nil); e != nil {
			return "", e
		}
		if e = installFile(path, dest); e != nil {
			return "", e
		}
	case K9sTool:
		url := "https://github.com/derailed/k9s/releases/latest/download/k9s_Darwin_" + arch + ".tar.gz"
		tarball := filepath.Join(tmp, "k9s.tar.gz")
		i.appendLog(tool, fmt.Sprintf("$ curl -fsSL -o %s %s", tarball, url))
		if e := i.runLogged(ctx, tool, "curl", []string{"-fsSL", "-o", tarball, url}, 600*time.Second); e != nil {
			return "", e
		}
		sums, e := i.fetchText(ctx, "https://github.com/derailed/k9s/releases/latest/download/checksums.sha256")
		if e != nil {
			return "", e
		}
		i.appendLog(tool, "verifying sha256")
		name := "k9s_Darwin_" + arch + ".tar.gz"
		if e = VerifySHA256(tarball, sums, &name); e != nil {
			return "", e
		}
		i.appendLog(tool, "$ tar -xzf k9s.tar.gz k9s")
		if e = i.runLogged(ctx, tool, "tar", []string{"-xzf", tarball, "-C", tmp, "k9s"}, 120*time.Second); e != nil {
			return "", e
		}
		if e = installFile(filepath.Join(tmp, "k9s"), dest); e != nil {
			return "", e
		}
	default:
		return "", fmt.Errorf("unknown Kubernetes tool")
	}
	if v := i.verify(ctx, tool, dest); v != nil {
		i.appendLog(tool, string(tool)+" "+*v)
		return dest, nil
	}
	return "", fmt.Errorf("%s was downloaded but does not run", dest)
}
