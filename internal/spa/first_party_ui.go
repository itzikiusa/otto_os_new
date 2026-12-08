package spa

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
)

const (
	firstPartyUIPrefix             = "/first-party-plugins"
	firstPartyImportMapAsset       = "otto-installed-plugin-import-map.json"
	firstPartyPackageManifestName  = "otto-plugin.json"
	firstPartyUIManifestRelPath    = "ui/manifest.json"
	firstPartyPrivateNoCache       = "private, no-cache"
	firstPartySVGSandboxCSP        = "sandbox; default-src 'none'; style-src 'unsafe-inline'"
	firstPartyMaxActivationBytes   = 4096
	firstPartyMaxManifestBytes     = 256 * 1024
	firstPartyMaxUIManifestBytes   = 4 * 1024 * 1024
	firstPartyMaxAssetBytes        = 64 * 1024 * 1024
	firstPartyMaxBinaryBytes       = 256 * 1024 * 1024
	firstPartyMaxAssetPathLen      = 237
	firstPartyMaxAssetSlashes      = 15
	envFirstPartyPluginDir         = "OTTO_FIRST_PARTY_PLUGIN_DIR"
	envDesktopFirstPartyPluginDir  = "OTTO_DESKTOP_FIRST_PARTY_PLUGIN_DIR"
	firstPartyImportMapElementOpen = `<script type="importmap" id="otto-installed-plugin-map">`
)

var (
	firstPartyCanonicalSlugs = map[string]struct{}{
		"agents":          {},
		"api":             {},
		"aws":             {},
		"browser":         {},
		"ci":              {},
		"connectors":      {},
		"containers":      {},
		"git":             {},
		"home":            {},
		"ide":             {},
		"insights":        {},
		"kubernetes":      {},
		"mcp":             {},
		"personal-agents": {},
		"product":         {},
		"rooms":           {},
		"skills-lab":      {},
		"threads":         {},
		"usage":           {},
		"vault":           {},
		"workflows":       {},
	}
	// Matches ui/src/lib/installedPluginUi.ts RELEASE_VERSION exactly.
	firstPartyReleaseVersionRe = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-rc\.(0|[1-9]\d*))?(?:\+source\.[0-9a-f]{12})?$`)
	// Matches ui/src/lib/installedPluginUi.ts ASSET exactly.
	firstPartyAssetRelPathRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(?:/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)
	// Matches host facade chunks emitted into otto-installed-plugin-import-map.json.
	firstPartyHostModuleURLRe = regexp.MustCompile(`^/assets/[A-Za-z0-9_.-]+-[A-Za-z0-9_-]{8}\.js$`)
	// Safe installed UI asset MIME allowlist matching crates/otto-plugin-assets/src/ui_assets.rs.
	firstPartySafeAssetMIMEs = map[string]string{
		"mjs":   "text/javascript",
		"js":    "text/javascript",
		"css":   "text/css",
		"json":  "application/json",
		"wasm":  "application/wasm",
		"svg":   "image/svg+xml",
		"png":   "image/png",
		"jpg":   "image/jpeg",
		"jpeg":  "image/jpeg",
		"gif":   "image/gif",
		"webp":  "image/webp",
		"avif":  "image/avif",
		"woff":  "font/woff",
		"woff2": "font/woff2",
		"ttf":   "font/ttf",
		"otf":   "font/otf",
		"mp3":   "audio/mpeg",
		"wav":   "audio/wav",
		"ogg":   "audio/ogg",
		"mp4":   "video/mp4",
		"webm":  "video/webm",
	}
)

// ResolveFirstPartyPluginDir resolves the profile's first-party plugin root
// using the exact daemon/supervisor precedence:
// OTTO_FIRST_PARTY_PLUGIN_DIR > OTTO_DESKTOP_FIRST_PARTY_PLUGIN_DIR > <dataDir>/first-party-plugins.
func ResolveFirstPartyPluginDir(lookupEnv func(string) (string, bool), dataDir string) string {
	if lookupEnv != nil {
		if v, ok := lookupEnv(envFirstPartyPluginDir); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		if v, ok := lookupEnv(envDesktopFirstPartyPluginDir); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(strings.TrimSpace(dataDir), "first-party-plugins")
}

// VerifiedFirstPartyWorker identifies the executable covered by the active
// first-party descriptor. Consumers recheck bytes at the execution boundary.
type VerifiedFirstPartyWorker struct {
	Path, SHA256 string
}

// VerifiedActivePluginUI holds the verified descriptor and UI manifest bytes
// for one active first-party plugin version anchored to active.json.
type VerifiedActivePluginUI struct {
	Slug             string
	Version          string
	PkgDir           string
	UIManifestRaw    []byte
	UIManifestSHA256 string
	Assets           map[string]string
	Worker           VerifiedFirstPartyWorker
}

type stampedFile struct {
	path  string
	stamp fileStamp
}

type cachedVerifiedPluginUI struct {
	canonicalRoot string
	activation    []byte
	stamps        []stampedFile
	verified      *VerifiedActivePluginUI
}

// FirstPartyPluginUI serves verified installed first-party plugin UI manifests
// and assets from a single configured plugin root. Verified package metadata
// and worker executable stamps are cached per slug keyed on unchanged
// active.json bytes and Unix file identity/stamps (matching Rust
// crates/otto-plugin-assets/src/package.rs) so warm UI JS/CSS requests do not
// rehash multi-megabyte executables, while every requested UI asset is still
// SHA-256 verified on every request.
type FirstPartyPluginUI struct {
	root     string
	mu       sync.Mutex
	slugLock map[string]*sync.Mutex
	cache    map[string]*cachedVerifiedPluginUI
	hashHook func(path string)
}

// NewFirstPartyPluginUI constructs a verified first-party plugin UI asset server
// for pluginRoot. Returns nil when pluginRoot is empty.
func NewFirstPartyPluginUI(pluginRoot string) *FirstPartyPluginUI {
	trimmed := strings.TrimSpace(pluginRoot)
	if trimmed == "" {
		return nil
	}
	return &FirstPartyPluginUI{
		root:     trimmed,
		slugLock: make(map[string]*sync.Mutex),
		cache:    make(map[string]*cachedVerifiedPluginUI),
	}
}

// ResolveActive verifies `<root>/<slug>/active.json`, its package manifest
// `otto-plugin.json`, its worker executable digest (cached by verified file
// identity/stamps when unchanged), and its `ui/manifest.json` digest.
func (f *FirstPartyPluginUI) ResolveActive(slug string) (*VerifiedActivePluginUI, bool) {
	if f == nil || f.root == "" || !isCanonicalFirstPartySlug(slug) {
		return nil, false
	}
	absRoot, err := filepath.Abs(f.root)
	if err != nil {
		return nil, false
	}
	canonicalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, false
	}
	// Serialize cold validation per slug (matching Rust package.rs per-slug Mutex)
	// so parallel ES module/CSS fan-out hashes the worker executable once while
	// independent slugs remain concurrent.
	sl := f.lockForSlug(slug)
	sl.Lock()
	defer sl.Unlock()

	activePath := filepath.Join(canonicalRoot, slug, "active.json")
	activeRaw, _, err := readCanonicalBoundedRegularStamped(activePath, firstPartyMaxActivationBytes, false)
	if err != nil {
		f.evictCache(slug)
		return nil, false
	}

	// Fast path: reuse verified package + executable attestation when
	// active.json bytes and every stamped file identity/mtime/ctime/size match.
	if cached := f.lookupCache(slug, canonicalRoot, activeRaw); cached != nil {
		if allStampsCurrent(cached.stamps) {
			return cached.verified, true
		}
		f.evictCache(slug)
	}

	var kindProbe struct {
		Kind   string `json:"kind"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(activeRaw, &kindProbe); err != nil {
		return nil, false
	}
	var (
		version string
		pkgDir  string
		uiRaw   []byte
		uiSHA   string
		stamps  []stampedFile
		ok      bool
	)
	switch kindProbe.Kind {
	case "":
		version, pkgDir, uiRaw, uiSHA, stamps, ok = verifyWorkerActiveUI(canonicalRoot, slug, activeRaw, f.hashHook)
	case "ui_only":
		version, pkgDir, uiRaw, uiSHA, stamps, ok = verifyUIOnlyActiveUI(canonicalRoot, slug, activeRaw)
	default:
		return nil, false
	}
	if !ok {
		return nil, false
	}
	assets, ok := parseVerifiedUIManifestAssets(slug, uiRaw)
	if !ok {
		return nil, false
	}
	// Re-verify active.json and all stamped files did not change during validation.
	recheckRaw, _, err := readCanonicalBoundedRegularStamped(activePath, firstPartyMaxActivationBytes, false)
	if err != nil || !bytes.Equal(recheckRaw, activeRaw) || !allStampsCurrent(stamps) {
		return nil, false
	}
	verified := &VerifiedActivePluginUI{
		Slug:             slug,
		Version:          version,
		PkgDir:           pkgDir,
		UIManifestRaw:    uiRaw,
		UIManifestSHA256: uiSHA,
		Assets:           assets,
	}
	if kindProbe.Kind == "" {
		// verifyWorkerActiveUI's final stamp is the attested executable.
		verified.Worker = VerifiedFirstPartyWorker{Path: stamps[len(stamps)-1].path, SHA256: kindProbe.SHA256}
	}
	activationCopy := append([]byte(nil), activeRaw...)
	f.storeCache(slug, &cachedVerifiedPluginUI{
		canonicalRoot: canonicalRoot,
		activation:    activationCopy,
		stamps:        stamps,
		verified:      verified,
	})
	return verified, true
}

func (f *FirstPartyPluginUI) lockForSlug(slug string) *sync.Mutex {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slugLock == nil {
		f.slugLock = make(map[string]*sync.Mutex)
	}
	m := f.slugLock[slug]
	if m == nil {
		m = &sync.Mutex{}
		f.slugLock[slug] = m
	}
	return m
}

func (f *FirstPartyPluginUI) lookupCache(slug, canonicalRoot string, activeRaw []byte) *cachedVerifiedPluginUI {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := f.cache[slug]
	if entry == nil || entry.canonicalRoot != canonicalRoot || !bytes.Equal(entry.activation, activeRaw) {
		return nil
	}
	return entry
}

func (f *FirstPartyPluginUI) storeCache(slug string, entry *cachedVerifiedPluginUI) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		f.cache = make(map[string]*cachedVerifiedPluginUI)
	}
	f.cache[slug] = entry
}

func (f *FirstPartyPluginUI) evictCache(slug string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.cache, slug)
}

func allStampsCurrent(stamps []stampedFile) bool {
	if len(stamps) == 0 {
		return false
	}
	for i := range stamps {
		current, err := fileStampAt(stamps[i].path)
		if err != nil || current != stamps[i].stamp {
			return false
		}
	}
	return true
}

type activeDescriptorResponse struct {
	Plugin     string          `json:"plugin"`
	Version    string          `json:"version"`
	Manifest   string          `json:"manifest"`
	UIManifest json.RawMessage `json:"ui_manifest,omitempty"`
}

func includeManifestQuery(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	for _, part := range strings.Split(rawQuery, "&") {
		if part == "include_manifest=1" {
			return true
		}
	}
	return false
}

func ifNoneMatchMatches(values []string, tag string) bool {
	for i := range values {
		for _, item := range strings.Split(values[i], ",") {
			if strings.TrimSpace(item) == tag {
				return true
			}
		}
	}
	return false
}

func safeFirstPartyAssetPath(relPath string) bool {
	if len(relPath) == 0 || len(relPath) > firstPartyMaxAssetPathLen {
		return false
	}
	if strings.Count(relPath, "/") > firstPartyMaxAssetSlashes {
		return false
	}
	if !firstPartyAssetRelPathRe.MatchString(relPath) {
		return false
	}
	for _, segment := range strings.Split(relPath, "/") {
		if strings.HasSuffix(segment, ".") {
			return false
		}
	}
	return true
}

func safeFirstPartyAssetMIME(relPath string) (string, bool) {
	if !safeFirstPartyAssetPath(relPath) {
		return "", false
	}
	dot := strings.LastIndexByte(relPath, '.')
	if dot <= 0 || dot == len(relPath)-1 {
		return "", false
	}
	mime, ok := firstPartySafeAssetMIMEs[relPath[dot+1:]]
	return mime, ok
}

func (f *FirstPartyPluginUI) serve(writer http.ResponseWriter, request *http.Request, csp string) {
	writer.Header().Set("Content-Security-Policy", csp)
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("X-Frame-Options", "SAMEORIGIN")
	writer.Header().Set("Referrer-Policy", "same-origin")

	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writer.Header().Set("Allow", "GET, HEAD")
		writer.Header().Set("Cache-Control", "no-store")
		write(writer, request, http.StatusMethodNotAllowed, "text/plain; charset=utf-8", []byte("method not allowed"))
		return
	}
	if f == nil {
		writeNotFoundNoStore(writer, request)
		return
	}

	rawPath := request.URL.EscapedPath()
	// Reject percent-encoding or path traversal before splitting segments.
	if strings.ContainsRune(rawPath, '%') || !strings.HasPrefix(rawPath, firstPartyUIPrefix+"/") {
		writeNotFoundNoStore(writer, request)
		return
	}
	rest := strings.TrimPrefix(rawPath, firstPartyUIPrefix+"/")
	slug, tail, ok := strings.Cut(rest, "/")
	if !ok || !isCanonicalFirstPartySlug(slug) || tail == "" {
		writeNotFoundNoStore(writer, request)
		return
	}

	if tail == "active.json" {
		active, found := f.ResolveActive(slug)
		if !found {
			writeNotFoundNoStore(writer, request)
			return
		}
		// Verify current manifest bytes before publishing active discovery.
		manifestPath := filepath.Join(active.PkgDir, "ui", "manifest.json")
		manifestRaw, _, err := readCanonicalBoundedRegularStamped(manifestPath, firstPartyMaxUIManifestBytes, false)
		if err != nil || sha256HexBytes(manifestRaw) != active.UIManifestSHA256 {
			f.evictCache(slug)
			writeNotFoundNoStore(writer, request)
			return
		}
		payload := activeDescriptorResponse{
			Plugin:   active.Slug,
			Version:  active.Version,
			Manifest: fmt.Sprintf("%s/%s/%s/ui/manifest.json", firstPartyUIPrefix, active.Slug, active.Version),
		}
		if includeManifestQuery(request.URL.RawQuery) {
			payload.UIManifest = json.RawMessage(manifestRaw)
		}
		body, err := json.Marshal(payload)
		if err != nil {
			writeNotFoundNoStore(writer, request)
			return
		}
		writer.Header().Set("Cache-Control", "no-store")
		write(writer, request, http.StatusOK, "application/json", body)
		return
	}

	version, afterVer, ok := strings.Cut(tail, "/")
	if !ok || !firstPartyReleaseVersionRe.MatchString(version) {
		writeNotFoundNoStore(writer, request)
		return
	}
	relPath, ok := strings.CutPrefix(afterVer, "ui/")
	if !ok || relPath == "" {
		writeNotFoundNoStore(writer, request)
		return
	}
	mime, mimeOK := safeFirstPartyAssetMIME(relPath)
	if !mimeOK {
		writeNotFoundNoStore(writer, request)
		return
	}

	active, found := f.ResolveActive(slug)
	if !found || active.Version != version {
		writeNotFoundNoStore(writer, request)
		return
	}

	if relPath == "manifest.json" {
		// Even conditional or HEAD requests verify the current manifest bytes first.
		manifestPath := filepath.Join(active.PkgDir, "ui", "manifest.json")
		manifestRaw, _, err := readCanonicalBoundedRegularStamped(manifestPath, firstPartyMaxUIManifestBytes, false)
		if err != nil || sha256HexBytes(manifestRaw) != active.UIManifestSHA256 {
			f.evictCache(slug)
			writeNotFoundNoStore(writer, request)
			return
		}
		writeVerifiedAsset(writer, request, csp, mime, active.UIManifestSHA256, manifestRaw)
		return
	}

	expectedDigest, declared := active.Assets[relPath]
	if !declared || !validLowerHexSHA256(expectedDigest) {
		writeNotFoundNoStore(writer, request)
		return
	}

	// Even conditional or HEAD requests verify the current asset bytes first.
	assetPath := filepath.Join(active.PkgDir, "ui", filepath.FromSlash(relPath))
	data, _, err := readCanonicalBoundedRegularStamped(assetPath, firstPartyMaxAssetBytes, true)
	if err != nil || sha256HexBytes(data) != expectedDigest {
		writeNotFoundNoStore(writer, request)
		return
	}

	writeVerifiedAsset(writer, request, csp, mime, expectedDigest, data)
}

func writeVerifiedAsset(writer http.ResponseWriter, request *http.Request, baseCSP, mime, digest string, body []byte) {
	tag := `W/"sha256-` + digest + `"`
	writer.Header().Set("ETag", tag)
	writer.Header().Set("Cache-Control", firstPartyPrivateNoCache)
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	if mime == "image/svg+xml" {
		writer.Header().Set("Content-Security-Policy", firstPartySVGSandboxCSP)
	} else {
		writer.Header().Set("Content-Security-Policy", baseCSP)
	}
	if ifNoneMatchMatches(request.Header.Values("If-None-Match"), tag) {
		writer.WriteHeader(http.StatusNotModified)
		return
	}
	write(writer, request, http.StatusOK, mime, body)
}

func writeNotFoundNoStore(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	write(writer, request, http.StatusNotFound, "text/plain; charset=utf-8", []byte("installed plugin asset not found"))
}

// HasInstalledPluginImportMap reports whether assets includes a validated
// otto-installed-plugin-import-map.json whose host facade chunks exist.
func HasInstalledPluginImportMap(assets AssetLoader) bool {
	mapBytes, _ := prepareInstalledPluginImportMap(assets, CSP)
	return len(mapBytes) > 0
}

// prepareInstalledPluginImportMap validates otto-installed-plugin-import-map.json
// against the host AssetLoader and returns the raw JSON bytes plus a CSP policy
// augmented with the exact 'sha256-<base64>' digest for script-src.
func prepareInstalledPluginImportMap(assets AssetLoader, baseCSP string) ([]byte, string) {
	if assets == nil {
		return nil, baseCSP
	}
	raw, found := assets(firstPartyImportMapAsset)
	if !found || len(raw) == 0 {
		return nil, baseCSP
	}
	if bytes.Contains(bytes.ToLower(raw), []byte("</script")) {
		return nil, baseCSP
	}
	var parsed struct {
		Scopes map[string]map[string]string `json:"scopes"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Scopes) == 0 {
		return nil, baseCSP
	}
	loadedTargets := make(map[string]struct{})
	for scopeKey, mappings := range parsed.Scopes {
		trimmed, ok := strings.CutPrefix(scopeKey, firstPartyUIPrefix+"/")
		if !ok || !strings.HasSuffix(trimmed, "/") {
			return nil, baseCSP
		}
		slug := strings.TrimSuffix(trimmed, "/")
		if !isCanonicalFirstPartySlug(slug) || len(mappings) == 0 {
			return nil, baseCSP
		}
		for specifier, target := range mappings {
			if specifier == "" || !firstPartyHostModuleURLRe.MatchString(target) {
				return nil, baseCSP
			}
			if _, loaded := loadedTargets[target]; loaded {
				continue
			}
			if data, ok := assets(strings.TrimPrefix(target, "/")); !ok || len(data) == 0 {
				return nil, baseCSP
			}
			loadedTargets[target] = struct{}{}
		}
	}
	sum := sha256.Sum256(raw)
	hash := base64.StdEncoding.EncodeToString(sum[:])
	policy := strings.Replace(baseCSP, "script-src 'self'", "script-src 'self' 'sha256-"+hash+"'", 1)
	return raw, policy
}

func injectImportMapHTML(indexHTML, mapBytes []byte) []byte {
	if len(mapBytes) == 0 {
		return indexHTML
	}
	marker := []byte("<head>")
	idx := bytes.Index(indexHTML, marker)
	if idx < 0 {
		return indexHTML
	}
	var out bytes.Buffer
	out.Grow(len(indexHTML) + len(firstPartyImportMapElementOpen) + len(mapBytes) + len("</script>"))
	out.Write(indexHTML[:idx+len(marker)])
	out.WriteString(firstPartyImportMapElementOpen)
	out.Write(mapBytes)
	out.WriteString("</script>")
	out.Write(indexHTML[idx+len(marker):])
	return out.Bytes()
}

func verifyWorkerActiveUI(canonicalRoot, slug string, activeRaw []byte, onHash func(string)) (string, string, []byte, string, []stampedFile, bool) {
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
		return "", "", nil, "", nil, false
	}
	expectedAsset := fmt.Sprintf("otto-plugin-%s-%s-%s", slug, runtime.GOOS, runtime.GOARCH)
	if selection.Kind != "" ||
		selection.Asset != expectedAsset ||
		!firstPartyReleaseVersionRe.MatchString(selection.Version) ||
		selection.Package.Manifest != firstPartyPackageManifestName ||
		!validLowerHexSHA256(selection.SHA256) ||
		!validLowerHexSHA256(selection.Package.SHA256) ||
		!validLowerHexSHA256(selection.Package.ArchiveSHA256) {
		return "", "", nil, "", nil, false
	}
	pkgDir := filepath.Join(canonicalRoot, slug, "versions", selection.Version)
	manifestPath := filepath.Join(pkgDir, firstPartyPackageManifestName)
	manifestRaw, manifestStamp, err := readCanonicalBoundedRegularStamped(manifestPath, firstPartyMaxManifestBytes, false)
	if err != nil || sha256HexBytes(manifestRaw) != selection.Package.SHA256 {
		return "", "", nil, "", nil, false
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
		return "", "", nil, "", nil, false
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
		return "", "", nil, "", nil, false
	}
	uiPath := filepath.Join(pkgDir, "ui", "manifest.json")
	uiRaw, uiStamp, err := readCanonicalBoundedRegularStamped(uiPath, firstPartyMaxUIManifestBytes, false)
	if err != nil || sha256HexBytes(uiRaw) != manifest.UI.SHA256 {
		return "", "", nil, "", nil, false
	}
	exePath := filepath.Join(pkgDir, selection.Asset)
	exeStamp, err := verifyCanonicalRegularDigestStamped(exePath, manifest.Executable.SHA256, firstPartyMaxBinaryBytes, onHash)
	if err != nil {
		return "", "", nil, "", nil, false
	}
	stamps := []stampedFile{
		{path: manifestPath, stamp: manifestStamp},
		{path: uiPath, stamp: uiStamp},
		{path: exePath, stamp: exeStamp},
	}
	return selection.Version, pkgDir, uiRaw, manifest.UI.SHA256, stamps, true
}

func verifyUIOnlyActiveUI(canonicalRoot, slug string, activeRaw []byte) (string, string, []byte, string, []stampedFile, bool) {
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
		return "", "", nil, "", nil, false
	}
	baseTag := selection.Version
	if plus := strings.IndexByte(baseTag, '+'); plus >= 0 {
		baseTag = baseTag[:plus]
	}
	if selection.Kind != "ui_only" ||
		!firstPartyReleaseVersionRe.MatchString(selection.Version) ||
		selection.Package.Manifest != firstPartyPackageManifestName ||
		!validLowerHexSHA256(selection.Package.SHA256) ||
		!validLowerHexSHA256(selection.Package.ArchiveSHA256) ||
		selection.Source.Tag != baseTag ||
		!validLowerHexLength(selection.Source.Commit, 40) ||
		!validLowerHexSHA256(selection.Source.UIArchiveSHA256) {
		return "", "", nil, "", nil, false
	}
	pkgDir := filepath.Join(canonicalRoot, slug, "versions", selection.Version)
	manifestPath := filepath.Join(pkgDir, firstPartyPackageManifestName)
	manifestRaw, manifestStamp, err := readCanonicalBoundedRegularStamped(manifestPath, firstPartyMaxManifestBytes, false)
	if err != nil || sha256HexBytes(manifestRaw) != selection.Package.SHA256 {
		return "", "", nil, "", nil, false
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
		return "", "", nil, "", nil, false
	}
	if (manifest.Schema != 1 && manifest.Schema != 2) ||
		manifest.Kind != "ui_only" ||
		manifest.HostABI != 1 ||
		manifest.Plugin != slug ||
		manifest.Version != selection.Version ||
		manifest.UI.Manifest != firstPartyUIManifestRelPath ||
		!validLowerHexSHA256(manifest.UI.SHA256) {
		return "", "", nil, "", nil, false
	}
	uiPath := filepath.Join(pkgDir, "ui", "manifest.json")
	uiRaw, uiStamp, err := readCanonicalBoundedRegularStamped(uiPath, firstPartyMaxUIManifestBytes, false)
	if err != nil || sha256HexBytes(uiRaw) != manifest.UI.SHA256 {
		return "", "", nil, "", nil, false
	}
	stamps := []stampedFile{
		{path: manifestPath, stamp: manifestStamp},
		{path: uiPath, stamp: uiStamp},
	}
	receiptPath := filepath.Join(pkgDir, ".otto-release.json")
	if _, statErr := os.Lstat(receiptPath); statErr == nil {
		receiptRaw, receiptStamp, recErr := readCanonicalBoundedRegularStamped(receiptPath, firstPartyMaxActivationBytes, false)
		if recErr != nil {
			return "", "", nil, "", nil, false
		}
		var receiptSelection struct {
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
		recDec := json.NewDecoder(bytes.NewReader(receiptRaw))
		recDec.DisallowUnknownFields()
		if err := recDec.Decode(&receiptSelection); err != nil || receiptSelection != selection {
			return "", "", nil, "", nil, false
		}
		stamps = append(stamps, stampedFile{path: receiptPath, stamp: receiptStamp})
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", "", nil, "", nil, false
	}
	return selection.Version, pkgDir, uiRaw, manifest.UI.SHA256, stamps, true
}

func parseVerifiedUIManifestAssets(slug string, uiRaw []byte) (map[string]string, bool) {
	var uiManifest struct {
		Schema uint8             `json:"schema"`
		Plugin string            `json:"plugin"`
		Assets map[string]string `json:"assets"`
	}
	if err := json.Unmarshal(uiRaw, &uiManifest); err != nil {
		return nil, false
	}
	if uiManifest.Schema != 1 || uiManifest.Plugin != slug || len(uiManifest.Assets) == 0 {
		return nil, false
	}
	for rel, digest := range uiManifest.Assets {
		if rel == "manifest.json" || !validLowerHexSHA256(digest) {
			return nil, false
		}
		if _, ok := safeFirstPartyAssetMIME(rel); !ok {
			return nil, false
		}
	}
	return uiManifest.Assets, true
}

func isCanonicalFirstPartySlug(slug string) bool {
	_, ok := firstPartyCanonicalSlugs[slug]
	return ok
}

func validLowerHexSHA256(v string) bool { return validLowerHexLength(v, 64) }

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

func sha256HexBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func fileStampAt(path string) (fileStamp, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return fileStamp{}, errors.New("package path is redirected")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fileStamp{}, err
	}
	return statFileStamp(info)
}

func readCanonicalBoundedRegularStamped(path string, maxBytes int64, allowEmpty bool) ([]byte, fileStamp, error) {
	preStamp, err := fileStampAt(path)
	if err != nil {
		return nil, fileStamp{}, err
	}
	if preStamp.length > maxBytes || (!allowEmpty && preStamp.length <= 0) {
		return nil, fileStamp{}, errors.New("package entry size invalid")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fileStamp{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fileStamp{}, err
	}
	openStamp, err := statFileStamp(info)
	if err != nil || openStamp != preStamp {
		return nil, fileStamp{}, errors.New("package entry changed before verification")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(raw)) != preStamp.length {
		return nil, fileStamp{}, errors.New("package entry changed while reading")
	}
	postInfo, err := f.Stat()
	if err != nil {
		return nil, fileStamp{}, err
	}
	postStamp, err := statFileStamp(postInfo)
	if err != nil || postStamp != preStamp {
		return nil, fileStamp{}, errors.New("package entry changed during verification")
	}
	return raw, preStamp, nil
}

func verifyCanonicalRegularDigestStamped(path string, expectedSHA256 string, maxBytes int64, onHash func(string)) (fileStamp, error) {
	preStamp, err := fileStampAt(path)
	if err != nil {
		return fileStamp{}, err
	}
	if preStamp.length <= 0 || preStamp.length > maxBytes || !validLowerHexSHA256(expectedSHA256) {
		return fileStamp{}, errors.New("package executable size or digest invalid")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fileStamp{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fileStamp{}, err
	}
	openStamp, err := statFileStamp(info)
	if err != nil || openStamp != preStamp {
		return fileStamp{}, errors.New("package executable changed before verification")
	}
	if onHash != nil {
		onHash(path)
	}
	h := sha256.New()
	written, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil || written != preStamp.length || hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return fileStamp{}, errors.New("package executable digest mismatch")
	}
	postInfo, err := f.Stat()
	if err != nil {
		return fileStamp{}, err
	}
	postStamp, err := statFileStamp(postInfo)
	if err != nil || postStamp != preStamp {
		return fileStamp{}, errors.New("package executable changed during verification")
	}
	if current, err := fileStampAt(path); err != nil || current != preStamp {
		return fileStamp{}, errors.New("package executable identity changed")
	}
	return preStamp, nil
}
