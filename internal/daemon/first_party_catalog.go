package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
)

const (
	firstPartyCatalogRoute          = "/api/v1/plugin-admin/first-party"
	firstPartyInstallRouteTemplate  = "/api/v1/plugin-admin/first-party/{slug}/install"
	firstPartyMaxActivationBytes    = 4096
	firstPartyMaxManifestBytes      = 256 * 1024
	firstPartyMaxUIManifestBytes    = 4 * 1024 * 1024
	firstPartyMaxBinaryBytes        = 256 * 1024 * 1024
	firstPartyMaxInstallBodyBytes   = 4096
	firstPartyPackageManifestName   = "otto-plugin.json"
	firstPartyUIManifestRelPath     = "ui/manifest.json"
	firstPartyDesktopForbiddenMsg   = "Use the owner's Otto desktop app on this Mac to install plugins"
	firstPartyDesktopHelperErrorMsg = "The bundled catalog helper could not be verified. Restart the daemon from Otto and try again."
)

var (
	firstPartyVersionPattern = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-rc\.(0|[1-9]\d*))?(?:\+source\.[0-9a-f]{12})?$`)
	firstPartyDisplayNames   = map[string]string{
		"agents":          "Agents",
		"api":             "API Client",
		"aws":             "AWS",
		"browser":         "Browser",
		"ci":              "CI",
		"connectors":      "Connectors",
		"containers":      "Containers",
		"git":             "Git",
		"home":            "Home",
		"ide":             "IDE",
		"insights":        "Insights",
		"kubernetes":      "Kubernetes",
		"mcp":             "MCP",
		"personal-agents": "Personal Agents",
		"product":         "Product",
		"rooms":           "Rooms",
		"skills-lab":      "Skills Lab",
		"threads":         "Threads",
		"usage":           "Usage",
		"vault":           "Vault",
		"workflows":       "Workflows",
	}
	firstPartyForwardedHeaders = [...]string{
		"Forwarded",
		"X-Forwarded-For",
		"X-Forwarded-Host",
		"X-Real-Ip",
		"Cf-Connecting-Ip",
		"Tailscale-Funnel-Request",
	}
	firstPartyInstallerEnvAllowlist = [...]string{
		"PATH",
		"HOME",
		"USERPROFILE",
		"XDG_CONFIG_HOME",
		"GH_CONFIG_DIR",
		"SystemRoot",
		"WINDIR",
		"LOCALAPPDATA",
		"TMPDIR",
		"TEMP",
		"TMP",
	}
)

// FirstPartyInstallJob mirrors ui/src/lib/api/types/first-party-plugins.ts
// `FirstPartyPluginInstallJob` and crates/otto-core/src/first_party_plugins/installer.rs `Job`.
type FirstPartyInstallJob struct {
	State    string  `json:"state"`
	Channel  string  `json:"channel"`
	Message  *string `json:"message"`
	Selected bool    `json:"selected,omitempty"`
}

// FirstPartyCatalogRow mirrors `FirstPartyPluginCatalogRow`.
type FirstPartyCatalogRow struct {
	Slug             string                `json:"slug"`
	Name             string                `json:"name"`
	InstalledVersion *string               `json:"installed_version"`
	InstalledChannel *string               `json:"installed_channel"`
	Job              *FirstPartyInstallJob `json:"job"`
}

// FirstPartyCatalog mirrors `FirstPartyPluginCatalog`.
type FirstPartyCatalog struct {
	Available bool                   `json:"available"`
	Reason    *string                `json:"reason"`
	Plugins   []FirstPartyCatalogRow `json:"plugins"`
}

// FirstPartyPackageInstaller optionally overrides the attested `otto-catalog install`
// subprocess for isolated mounted HTTP tests. Production leaves this nil.
type FirstPartyPackageInstaller func(ctx context.Context, root, slug, channel string) error

type firstPartyInstallInput struct {
	Channel string `json:"channel"`
	Select  bool   `json:"select"`
}

type configuredFirstPartyInstaller struct {
	root          string
	binary        string
	managedDigest string
}

type firstPartyCatalogRuntime struct {
	http          *borrowedHTTP
	ctx           context.Context
	cancel        context.CancelFunc
	tokens        *auth.Repo
	settings      *settings.SettingsRepo
	lookupEnv     func(string) (string, bool)
	dataDir       string
	allowWails    bool
	loadHostABI   func() ([]byte, bool)
	customInstall FirstPartyPackageInstaller
	logger        *slog.Logger

	mu     sync.Mutex
	closed bool
	jobs   map[string]FirstPartyInstallJob
	wg     sync.WaitGroup
	once   sync.Once
}

func composeFirstPartyCatalog(
	parent context.Context,
	store *state.Store,
	tokens *auth.Repo,
	dataDir string,
	options BootOptions,
	logger *slog.Logger,
) (*firstPartyCatalogRuntime, error) {
	if parent == nil || store == nil || tokens == nil {
		return nil, errors.New("first-party catalog requires lifetime, store and auth repo")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(parent)
	lookup := lookupEnvFrom(options.Environment)
	loadABI := func() ([]byte, bool) {
		if options.Assets != nil {
			return options.Assets(installedPluginABIPath)
		}
		dir := options.UIAssetDir
		if dir == "" {
			if configured, ok := lookup("OTTO_UI_DIST_DIR"); ok && configured != "" {
				dir = configured
			}
		}
		if dir == "" {
			return nil, false
		}
		assets, err := spa.NewDirectory(dir)
		if err != nil {
			return nil, false
		}
		defer func() { _ = assets.Close() }()
		return assets.Load(installedPluginABIPath)
	}
	r := &firstPartyCatalogRuntime{
		ctx:           ctx,
		cancel:        cancel,
		tokens:        tokens,
		settings:      settings.New(store),
		lookupEnv:     lookup,
		dataDir:       strings.TrimSpace(dataDir),
		allowWails:    options.HostOptions.AllowWailsNativeOrigin,
		loadHostABI:   loadABI,
		customInstall: options.FirstPartyInstaller,
		logger:        logger,
		jobs:          make(map[string]FirstPartyInstallJob),
	}
	var err error
	r.http, err = newBorrowedHTTP(ctx, http.HandlerFunc(r.serve))
	if err != nil {
		cancel()
		return nil, err
	}
	return r, nil
}

func (r *firstPartyCatalogRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.cancel()
		r.wg.Wait()
		if r.http != nil {
			r.http.Close()
		}
	})
}

func (r *firstPartyCatalogRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.http.ServeHTTP(w, q)
}

func firstPartyCatalogMatch(escapedPath string) (kind string, slug string, ok bool) {
	if escapedPath == firstPartyCatalogRoute {
		return "list", "", true
	}
	tail, hasPrefix := strings.CutPrefix(escapedPath, firstPartyCatalogRoute+"/")
	if !hasPrefix {
		return "", "", false
	}
	parts := strings.Split(tail, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] == "install" {
		return "install", parts[0], true
	}
	return "", "", false
}

func dispatchFirstPartyCatalog(next http.Handler, catalog *firstPartyCatalogRuntime) http.Handler {
	if catalog == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		kind, _, ok := firstPartyCatalogMatch(q.URL.EscapedPath())
		if !ok {
			next.ServeHTTP(w, q)
			return
		}
		if kind == "list" {
			telemetryrequest.SelectedRoute(q, firstPartyCatalogRoute)
		} else {
			telemetryrequest.SelectedRoute(q, firstPartyInstallRouteTemplate)
		}
		catalog.ServeHTTP(w, q)
	})
}

func (r *firstPartyCatalogRuntime) serve(w http.ResponseWriter, q *http.Request) {
	kind, rawSlug, ok := firstPartyCatalogMatch(q.URL.EscapedPath())
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch kind {
	case "list":
		if q.Method != http.MethodGet && q.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
	case "install":
		if q.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
	}

	if err := r.requireDesktopOwner(q); err != nil {
		WriteProblem(w, err)
		return
	}

	if kind == "list" {
		writeJSON(w, q, http.StatusOK, r.catalogSnapshot())
		return
	}

	slug, err := url.PathUnescape(rawSlug)
	if err != nil || !utf8.ValidString(slug) || !isCanonicalFirstPartySlug(slug) {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "Choose a plugin from the Otto catalog"})
		return
	}

	var input firstPartyInstallInput
	if err := decodeStrictFirstPartyInstall(q.Body, &input); err != nil {
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "Choose the Stable or RC release channel"})
		return
	}

	job, status, problem, err := r.startInstall(slug, input.Channel, input.Select)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	if problem != nil {
		writeJSON(w, q, status, problem)
		return
	}
	writeJSON(w, q, http.StatusAccepted, job)
}

func (r *firstPartyCatalogRuntime) requireDesktopOwner(q *http.Request) error {
	authCtx, err := awsFullAuthContext(r.tokens)(q)
	if err != nil {
		return err
	}
	human := authCtx.ManagedSessionID == nil && authCtx.MCPSessionID == nil && !authCtx.MCPOnly && authCtx.Scope == nil
	if !human {
		return core.Error{Kind: core.Forbidden, Detail: firstPartyDesktopForbiddenMsg}
	}
	if !authCtx.EffectiveUser.IsRoot || authCtx.RealUser.ID != authCtx.EffectiveUser.ID {
		return core.Error{Kind: core.Forbidden, Detail: firstPartyDesktopForbiddenMsg}
	}
	origin := q.Header.Get("Origin")
	desktopOrigin := origin == "tauri://localhost" || origin == "http://tauri.localhost" || (r.allowWails && origin == "wails://wails")
	if !desktopOrigin {
		return core.Error{Kind: core.Forbidden, Detail: firstPartyDesktopForbiddenMsg}
	}
	for i := range firstPartyForwardedHeaders {
		if q.Header.Get(firstPartyForwardedHeaders[i]) != "" {
			return core.Error{Kind: core.Forbidden, Detail: firstPartyDesktopForbiddenMsg}
		}
	}
	if !requestPeerIsLoopback(q.RemoteAddr) {
		return core.Error{Kind: core.Forbidden, Detail: firstPartyDesktopForbiddenMsg}
	}
	return nil
}

func requestPeerIsLoopback(remoteAddr string) bool {
	if remoteAddr == "" {
		return false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func decodeStrictFirstPartyInstall(body io.Reader, dst *firstPartyInstallInput) error {
	if body == nil {
		return errors.New("empty body")
	}
	raw, err := io.ReadAll(io.LimitReader(body, firstPartyMaxInstallBodyBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > firstPartyMaxInstallBodyBytes {
		return errors.New("invalid body")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing body")
	}
	if dst.Channel != "stable" && dst.Channel != "rc" {
		return errors.New("invalid channel")
	}
	return nil
}

func isCanonicalFirstPartySlug(slug string) bool {
	_, ok := firstPartyDisplayNames[slug]
	return ok
}

func firstPartyChannelOfVersion(version string) string {
	if strings.Contains(version, "-rc.") {
		return "rc"
	}
	return "stable"
}

func (r *firstPartyCatalogRuntime) configuredActivationRoot() (string, bool) {
	if explicitDir, ok := r.lookupEnv(envFirstPartyPluginDir); ok && strings.TrimSpace(explicitDir) != "" {
		explicitDir = strings.TrimSpace(explicitDir)
		if filepath.IsAbs(explicitDir) {
			return explicitDir, true
		}
		return "", false
	}
	if desktopDir, ok := r.lookupEnv(envDesktopFirstPartyPluginDir); ok && strings.TrimSpace(desktopDir) != "" {
		desktopDir = strings.TrimSpace(desktopDir)
		if filepath.IsAbs(desktopDir) {
			return desktopDir, true
		}
		return "", false
	}
	if r.dataDir != "" {
		fallback := filepath.Join(r.dataDir, "first-party-plugins")
		if filepath.IsAbs(fallback) {
			if info, err := os.Stat(fallback); err == nil && info.IsDir() {
				return fallback, true
			}
		}
	}
	return "", false
}

func (r *firstPartyCatalogRuntime) configuredInstaller() (configuredFirstPartyInstaller, string) {
	root, ok := r.configuredActivationRoot()
	if !ok {
		return configuredFirstPartyInstaller{}, "Set OTTO_FIRST_PARTY_PLUGIN_DIR to an absolute install directory."
	}
	if r.customInstall != nil {
		return configuredFirstPartyInstaller{root: root}, ""
	}
	explicitBin, hasExplicit := r.lookupEnv(envFirstPartyCatalogBin)
	binary := explicitBin
	managed := !hasExplicit
	if managed {
		desktopBin, okDesktop := r.lookupEnv(envDesktopFirstPartyCatalogBin)
		if !okDesktop {
			return configuredFirstPartyInstaller{}, "Set OTTO_FIRST_PARTY_CATALOG_BIN to the trusted local catalog executable."
		}
		binary = desktopBin
	}
	if !filepath.IsAbs(binary) {
		return configuredFirstPartyInstaller{}, "Set OTTO_FIRST_PARTY_CATALOG_BIN to the trusted local catalog executable."
	}
	canonical, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return configuredFirstPartyInstaller{}, "The configured catalog executable could not be found."
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return configuredFirstPartyInstaller{}, "The configured catalog executable could not be read."
	}
	if !isTrustedCatalogExecutableInfo(info) {
		return configuredFirstPartyInstaller{}, "Configure an executable file owned by this account or root and writable only by its owner."
	}
	managedDigest := ""
	if managed {
		digest, okDigest := r.lookupEnv(envDesktopFirstPartyCatalogSHA)
		if !okDigest || !validLowerHexSHA256(digest) {
			return configuredFirstPartyInstaller{}, firstPartyDesktopHelperErrorMsg
		}
		managedDigest = digest
	}
	return configuredFirstPartyInstaller{
		root:          root,
		binary:        canonical,
		managedDigest: managedDigest,
	}, ""
}

func isTrustedCatalogExecutableInfo(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}
	perm := info.Mode().Perm()
	if perm&0111 == 0 || perm&0022 != 0 {
		return false
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if stat.Uid != 0 && int(stat.Uid) != os.Geteuid() {
			return false
		}
	}
	return true
}

func (r *firstPartyCatalogRuntime) catalogSnapshot() FirstPartyCatalog {
	installer, unavailableReason := r.configuredInstaller()
	root, _ := r.configuredActivationRoot()
	if installer.root != "" {
		root = installer.root
	}
	slugs := meta.CanonicalFirstPartySlugs()
	rows := make([]FirstPartyCatalogRow, 0, len(slugs))

	r.mu.Lock()
	jobsCopy := make(map[string]FirstPartyInstallJob, len(r.jobs))
	for k, v := range r.jobs {
		jobsCopy[k] = v
	}
	r.mu.Unlock()

	for i := range slugs {
		slug := slugs[i]
		var installedVersion *string
		var installedChannel *string
		if root != "" {
			if ver, ok := verifiedActiveFirstPartyVersion(root, slug); ok {
				v := ver
				ch := firstPartyChannelOfVersion(ver)
				installedVersion = &v
				installedChannel = &ch
			}
		}
		var jobPtr *FirstPartyInstallJob
		if j, exists := jobsCopy[slug]; exists {
			copied := j
			jobPtr = &copied
		}
		rows = append(rows, FirstPartyCatalogRow{
			Slug:             slug,
			Name:             firstPartyDisplayNames[slug],
			InstalledVersion: installedVersion,
			InstalledChannel: installedChannel,
			Job:              jobPtr,
		})
	}
	var reasonPtr *string
	if unavailableReason != "" {
		msg := unavailableReason
		reasonPtr = &msg
	}
	return FirstPartyCatalog{
		Available: unavailableReason == "",
		Reason:    reasonPtr,
		Plugins:   rows,
	}
}

func (r *firstPartyCatalogRuntime) startInstall(
	slug string,
	channel string,
	selectAfter bool,
) (FirstPartyInstallJob, int, *core.Problem, error) {
	installer, unavailableReason := r.configuredInstaller()
	if unavailableReason != "" {
		return FirstPartyInstallJob{}, http.StatusServiceUnavailable, &core.Problem{
			Code:    "installer_unavailable",
			Message: unavailableReason,
		}, nil
	}
	var attestedInfo os.FileInfo
	if r.customInstall == nil && installer.managedDigest != "" {
		canonical, info, err := verifyManagedCatalogExecutable(installer.binary, installer.managedDigest)
		if err != nil {
			return FirstPartyInstallJob{}, http.StatusServiceUnavailable, &core.Problem{
				Code:    "installer_unavailable",
				Message: firstPartyDesktopHelperErrorMsg,
			}, nil
		}
		installer.binary = canonical
		attestedInfo = info
	}

	installing := FirstPartyInstallJob{
		State:   "installing",
		Channel: channel,
		Message: nil,
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return FirstPartyInstallJob{}, http.StatusServiceUnavailable, &core.Problem{
			Code:    "installer_unavailable",
			Message: "Daemon is shutting down.",
		}, nil
	}
	for _, existing := range r.jobs {
		if existing.State == "installing" {
			r.mu.Unlock()
			return FirstPartyInstallJob{}, 0, nil, core.Error{
				Kind:   core.Conflict,
				Detail: "Wait for the current plugin installation to finish",
			}
		}
	}
	r.jobs[slug] = installing
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		selected, failMsg := r.executeAndSelect(installer, attestedInfo, slug, channel, selectAfter)
		finalJob := FirstPartyInstallJob{
			State:    "installed",
			Channel:  channel,
			Selected: selected,
		}
		if failMsg != "" {
			msg := failMsg
			finalJob.State = "failed"
			finalJob.Selected = false
			finalJob.Message = &msg
		}
		r.mu.Lock()
		r.jobs[slug] = finalJob
		r.mu.Unlock()
	}()

	return installing, http.StatusAccepted, nil, nil
}

func (r *firstPartyCatalogRuntime) executeAndSelect(
	installer configuredFirstPartyInstaller,
	attestedInfo os.FileInfo,
	slug string,
	channel string,
	selectAfter bool,
) (bool, string) {
	if r.customInstall != nil {
		if err := r.customInstall(r.ctx, installer.root, slug, channel); err != nil {
			return false, "Installation failed. Check the connection and catalog setup, then retry."
		}
	} else {
		if failMsg := r.execCatalogInstall(installer, attestedInfo, slug, channel); failMsg != "" {
			return false, failMsg
		}
	}
	ver, ok := verifiedActiveFirstPartyVersion(installer.root, slug)
	if !ok || firstPartyChannelOfVersion(ver) != channel {
		return false, "The installed release could not be verified. Check the catalog and try installing again."
	}
	if !selectAfter {
		return false, ""
	}
	selected, err := r.settings.SelectInstalledFirstParty(r.ctx, slug)
	if err != nil {
		r.logger.Warn("could not record the verified first-party selection", "slug", slug, "error", err)
		return false, "The package was verified, but Otto couldn’t save the choice. Retry the installation."
	}
	return selected, ""
}

func (r *firstPartyCatalogRuntime) execCatalogInstall(
	installer configuredFirstPartyInstaller,
	attestedInfo os.FileInfo,
	slug string,
	channel string,
) string {
	if attestedInfo != nil {
		after, err := os.Lstat(installer.binary)
		if err != nil || !os.SameFile(attestedInfo, after) || attestedInfo.Size() != after.Size() || !attestedInfo.ModTime().Equal(after.ModTime()) {
			return firstPartyDesktopHelperErrorMsg
		}
	}
	abiBytes, hasABI := r.loadHostABI()
	args := []string{"install", "--root", installer.root, "--channel", channel}
	if hasABI && len(abiBytes) > 0 {
		args = append(args, "--host-ui-abi-stdin")
	}
	args = append(args, slug)

	runCtx, cancel := context.WithTimeout(r.ctx, distributionSeedTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, installer.binary, args...)
	env := []string{
		"GH_PROMPT_DISABLED=1",
		"GH_NO_UPDATE_NOTIFIER=1",
		"GIT_TERMINAL_PROMPT=0",
	}
	for i := range firstPartyInstallerEnvAllowlist {
		key := firstPartyInstallerEnvAllowlist[i]
		if val, ok := r.lookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	var stdinPipe io.WriteCloser
	var err error
	if hasABI && len(abiBytes) > 0 {
		stdinPipe, err = cmd.StdinPipe()
		if err != nil {
			return "Couldn’t send the embedded UI compatibility receipt to the local catalog."
		}
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "Couldn’t read the installer status."
	}
	if err := cmd.Start(); err != nil {
		return "Couldn’t start the local catalog. Check the executable and try again."
	}

	var (
		writeErr  error
		stderrRaw []byte
		stderrErr error
		ioWait    sync.WaitGroup
	)
	if stdinPipe != nil {
		ioWait.Add(1)
		go func() {
			defer ioWait.Done()
			_, writeErr = stdinPipe.Write(abiBytes)
			closeErr := stdinPipe.Close()
			if writeErr == nil {
				writeErr = closeErr
			}
		}()
	}
	ioWait.Add(1)
	go func() {
		defer ioWait.Done()
		stderrRaw, stderrErr = io.ReadAll(io.LimitReader(stderrPipe, distributionSeedMaxDiagnosticBytes))
	}()
	ioWait.Wait()
	waitErr := cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		if slug == "home" {
			return "The installation timed out. Check the connection and GitHub CLI setup, then retry."
		}
		return "The installation timed out. Check the connection and local Go installation, then retry."
	}
	if waitErr != nil {
		return classifyFirstPartyInstallFailure(slug, stderrRaw)
	}
	if writeErr != nil {
		return "Couldn’t send the embedded UI compatibility receipt to the local catalog."
	}
	if stderrErr != nil {
		return "Couldn’t read the installer result. Refresh to check the active version before retrying."
	}
	return ""
}

func classifyFirstPartyInstallFailure(slug string, diagnostic []byte) string {
	text := strings.ToLower(string(diagnostic))
	switch {
	case strings.Contains(text, "plugin ui is incompatible with this embedded otto ui"):
		return "This plugin release is incompatible with the UI in this Otto build. Choose another channel or update Otto."
	case strings.Contains(text, "flag provided but not defined: -host-ui-abi-stdin"):
		return "Update the local plugin catalog to install plugins for this Otto build."
	case strings.Contains(text, "no compatible published"):
		return "This channel has no compatible release. Choose the other channel or check the catalog."
	case strings.Contains(text, "go 1.27") || strings.Contains(text, "local go") || strings.Contains(text, "release go"):
		return "Check the local Go 1.27 installation and try again."
	case strings.Contains(text, "gh auth") || strings.Contains(text, "authentication") || strings.Contains(text, "bad credentials"):
		return "Sign in to the GitHub CLI on this Mac and try again."
	case strings.Contains(text, "executable file not found") && strings.Contains(text, "gh"):
		return "Install the GitHub CLI on this Mac and try again."
	case slug == "home":
		return "Installation failed. Check the connection and GitHub CLI setup, then retry."
	default:
		return "Installation failed. Check the connection and local Go and GitHub CLI setup, then retry."
	}
}

// verifiedActiveFirstPartyVersion verifies the active package under
// `<root>/<slug>/active.json` using the exact otto-plugin-assets worker and
// ui_only manifest/digest contracts (O_NOFOLLOW + canonical paths + SHA-256).
func verifiedActiveFirstPartyVersion(root string, slug string) (string, bool) {
	if !isCanonicalFirstPartySlug(slug) || !filepath.IsAbs(root) {
		return "", false
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	activeRaw, err := readCanonicalBoundedRegular(filepath.Join(canonicalRoot, slug, "active.json"), firstPartyMaxActivationBytes)
	if err != nil {
		return "", false
	}
	var kindProbe struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(activeRaw, &kindProbe); err != nil {
		return "", false
	}
	if kindProbe.Kind == "ui_only" {
		return verifyUIOnlyActivePackage(canonicalRoot, slug, activeRaw)
	}
	if kindProbe.Kind != "" {
		return "", false
	}
	return verifyWorkerActivePackage(canonicalRoot, slug, activeRaw)
}

func verifyWorkerActivePackage(canonicalRoot, slug string, activeRaw []byte) (string, bool) {
	var selection struct {
		Kind    string `json:"kind"`
		Version string `json:"version"`
		Asset   string `json:"asset"`
		SHA256  string `json:"sha256"`
		Package struct {
			Manifest      string `json:"manifest"`
			SHA256        string `json:"sha256"`
			ArchiveSHA256 string `json:"archive_sha256"`
		} `json:"package"`
	}
	if err := json.Unmarshal(activeRaw, &selection); err != nil {
		return "", false
	}
	expectedAsset := fmt.Sprintf("otto-plugin-%s-%s-%s", slug, runtime.GOOS, runtime.GOARCH)
	if selection.Kind != "" ||
		selection.Asset != expectedAsset ||
		!firstPartyVersionPattern.MatchString(selection.Version) ||
		selection.Package.Manifest != firstPartyPackageManifestName ||
		!validLowerHexSHA256(selection.SHA256) ||
		!validLowerHexSHA256(selection.Package.SHA256) ||
		!validLowerHexSHA256(selection.Package.ArchiveSHA256) {
		return "", false
	}
	pkgDir := filepath.Join(canonicalRoot, slug, "versions", selection.Version)
	manifestRaw, err := readCanonicalBoundedRegular(filepath.Join(pkgDir, firstPartyPackageManifestName), firstPartyMaxManifestBytes)
	if err != nil || sha256HexBytes(manifestRaw) != selection.Package.SHA256 {
		return "", false
	}
	var manifest struct {
		Schema         uint8  `json:"schema"`
		Plugin         string `json:"plugin"`
		Version        string `json:"version"`
		OS             string `json:"os"`
		Arch           string `json:"arch"`
		HostABI        uint8  `json:"host_abi"`
		WorkerProtocol uint8  `json:"worker_protocol"`
		Executable     struct {
			File   string `json:"file"`
			SHA256 string `json:"sha256"`
		} `json:"executable"`
		UI struct {
			Manifest string `json:"manifest"`
			SHA256   string `json:"sha256"`
		} `json:"ui"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return "", false
	}
	if manifest.Schema != 1 ||
		manifest.HostABI != 1 ||
		manifest.WorkerProtocol != 1 ||
		manifest.Plugin != slug ||
		manifest.Version != selection.Version ||
		manifest.OS != runtime.GOOS ||
		manifest.Arch != runtime.GOARCH ||
		manifest.Executable.File != selection.Asset ||
		manifest.Executable.SHA256 != selection.SHA256 ||
		manifest.UI.Manifest != firstPartyUIManifestRelPath ||
		!validLowerHexSHA256(manifest.UI.SHA256) {
		return "", false
	}
	uiRaw, err := readCanonicalBoundedRegular(filepath.Join(pkgDir, "ui", "manifest.json"), firstPartyMaxUIManifestBytes)
	if err != nil || sha256HexBytes(uiRaw) != manifest.UI.SHA256 {
		return "", false
	}
	if err := verifyCanonicalRegularDigest(filepath.Join(pkgDir, selection.Asset), manifest.Executable.SHA256, firstPartyMaxBinaryBytes); err != nil {
		return "", false
	}
	return selection.Version, true
}

func verifyUIOnlyActivePackage(canonicalRoot, slug string, activeRaw []byte) (string, bool) {
	var selection struct {
		Kind    string `json:"kind"`
		Version string `json:"version"`
		Package struct {
			Manifest      string `json:"manifest"`
			SHA256        string `json:"sha256"`
			ArchiveSHA256 string `json:"archive_sha256"`
		} `json:"package"`
		Source struct {
			Tag             string `json:"tag"`
			Commit          string `json:"commit"`
			UIArchiveSHA256 string `json:"ui_archive_sha256"`
		} `json:"source"`
	}
	dec := json.NewDecoder(bytes.NewReader(activeRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&selection); err != nil {
		return "", false
	}
	if selection.Kind != "ui_only" ||
		!firstPartyVersionPattern.MatchString(selection.Version) ||
		selection.Package.Manifest != firstPartyPackageManifestName ||
		!validLowerHexSHA256(selection.Package.SHA256) ||
		!validLowerHexSHA256(selection.Package.ArchiveSHA256) ||
		selection.Source.Tag != expectedUIOnlySourceTag(selection.Version) ||
		!validLowerHexLength(selection.Source.Commit, 40) ||
		!validLowerHexSHA256(selection.Source.UIArchiveSHA256) {
		return "", false
	}
	pkgDir := filepath.Join(canonicalRoot, slug, "versions", selection.Version)
	manifestRaw, err := readCanonicalBoundedRegular(filepath.Join(pkgDir, firstPartyPackageManifestName), firstPartyMaxManifestBytes)
	if err != nil || sha256HexBytes(manifestRaw) != selection.Package.SHA256 {
		return "", false
	}
	var manifest struct {
		Schema  uint8  `json:"schema"`
		Kind    string `json:"kind"`
		Plugin  string `json:"plugin"`
		Version string `json:"version"`
		HostABI uint8  `json:"host_abi"`
		UI      struct {
			Manifest string `json:"manifest"`
			SHA256   string `json:"sha256"`
		} `json:"ui"`
	}
	decManifest := json.NewDecoder(bytes.NewReader(manifestRaw))
	decManifest.DisallowUnknownFields()
	if err := decManifest.Decode(&manifest); err != nil {
		return "", false
	}
	if (manifest.Schema != 1 && manifest.Schema != 2) ||
		manifest.Kind != "ui_only" ||
		manifest.HostABI != 1 ||
		manifest.Plugin != slug ||
		manifest.Version != selection.Version ||
		manifest.UI.Manifest != firstPartyUIManifestRelPath ||
		!validLowerHexSHA256(manifest.UI.SHA256) {
		return "", false
	}
	uiRaw, err := readCanonicalBoundedRegular(filepath.Join(pkgDir, "ui", "manifest.json"), firstPartyMaxUIManifestBytes)
	if err != nil || sha256HexBytes(uiRaw) != manifest.UI.SHA256 {
		return "", false
	}
	return selection.Version, true
}

func validLowerHexLength(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func readCanonicalBoundedRegular(path string, maxBytes int64) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil, errors.New("package path is redirected")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("package entry is invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, errors.New("package entry changed while reading")
	}
	return raw, nil
}

func verifyCanonicalRegularDigest(path string, expectedSHA256 string, maxBytes int64) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return errors.New("package path is redirected")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return errors.New("package executable is invalid")
	}
	h := sha256.New()
	written, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil || written != info.Size() || hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return errors.New("package executable digest mismatch")
	}
	return nil
}

func expectedUIOnlySourceTag(version string) string {
	base := version
	if plus := strings.IndexByte(base, '+'); plus >= 0 {
		base = base[:plus]
	}
	if strings.HasPrefix(base, "v") {
		return base
	}
	return "v" + base
}
