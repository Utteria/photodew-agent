// SPDX-License-Identifier: MIT
package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultLatestReleaseURL   = "https://downloads.photodew.com/agent/latest.json"
	DefaultFallbackReleaseURL = "https://github.com/Utteria/photodew-agent/releases/latest"
	DefaultLatestReleaseAPI   = "https://api.github.com/repos/Utteria/photodew-agent/releases/latest"
	maxDownloadBytes          = 128 << 20 // 128 MB
)

type Status struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	AssetName       string `json:"assetName,omitempty"`
	AssetURL        string `json:"assetUrl,omitempty"`
	ChecksumsURL    string `json:"checksumsUrl,omitempty"`
	State           string `json:"state"` // idle | checking | downloading | verifying | installing | restarting | error
	Error           string `json:"error,omitempty"`
	CheckedAt       string `json:"checkedAt,omitempty"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Assets  []githubAsset `json:"assets"`
}

var defaultAllowedDownloadHosts = map[string]bool{
	"downloads.photodew.com":               true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
}

type Manager struct {
	mu                   sync.RWMutex
	currentVersion       string
	releaseAPI           string
	overrideErr          error
	client               *http.Client
	status               Status
	lastChecked          time.Time
	onRequestQuit        func()
	goos                 string
	goarch               string
	allowedDownloadHosts map[string]bool // nil in prod -> defaultAllowedDownloadHosts
	allowInsecureHTTP    bool            // false in prod; test/loopback-override only
}

func validateLoopbackManifestURL(raw string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", fmt.Errorf("invalid loopback manifest URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return "", "", fmt.Errorf("loopback manifest override requires http scheme, got %q", u.Scheme)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("loopback manifest override must not include userinfo, query, or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" {
		return "", "", fmt.Errorf("loopback manifest override rejected non-loopback host %q", host)
	}
	portStr := u.Port()
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", "", fmt.Errorf("loopback manifest override requires explicit valid port, got %q", portStr)
	}
	return u.String(), host, nil
}

func NewManager(currentVersion string) *Manager {
	m := &Manager{
		currentVersion: strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"),
		releaseAPI:     DefaultLatestReleaseURL,
		client:         &http.Client{Timeout: 20 * time.Second},
		status: Status{
			CurrentVersion: strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"),
			State:          "idle",
		},
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
	if envURL := strings.TrimSpace(os.Getenv("PHOTODEW_UPDATER_MANIFEST_URL")); envURL != "" {
		validated, host, err := validateLoopbackManifestURL(envURL)
		if err != nil {
			m.overrideErr = fmt.Errorf("PHOTODEW_UPDATER_MANIFEST_URL: %w", err)
		} else {
			m.releaseAPI = validated
			m.allowInsecureHTTP = true
			m.allowedDownloadHosts = map[string]bool{host: true}
		}
	}
	return m
}

func (m *Manager) SetOnRequestQuit(fn func()) {
	m.mu.Lock()
	m.onRequestQuit = fn
	m.mu.Unlock()
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

// CompareSemver returns -1 if a < b, 0 if a == b, 1 if a > b.
func CompareSemver(a, b string) int {
	pa := parseSemver(a)
	pb := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}

func expectedAssetName(goos, goarch string) string {
	switch goos {
	case "darwin":
		return fmt.Sprintf("PhotoDew-Agent-macos-%s.dmg", goarch)
	case "windows":
		return fmt.Sprintf("PhotoDew-Agent-windows-%s-setup.exe", goarch)
	case "linux":
		return fmt.Sprintf("PhotoDew-Agent-linux-%s.tar.gz", goarch)
	default:
		return ""
	}
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func parseSHA256Sums(text string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 {
			h := strings.ToLower(fields[0])
			if isHexSHA256(h) {
				out[fields[1]] = h
			}
		}
	}
	return out
}

func (m *Manager) validateDownloadURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("empty download URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid download URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(m.allowInsecureHTTP && scheme == "http") {
		return fmt.Errorf("disallowed URL scheme %q (https required)", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("missing download URL host")
	}
	hosts := m.allowedDownloadHosts
	if hosts == nil {
		hosts = defaultAllowedDownloadHosts
	}
	if !hosts[host] {
		return fmt.Errorf("disallowed download host %q", host)
	}
	return nil
}

func (m *Manager) newDownloadClient() *http.Client {
	var transport http.RoundTripper
	if m.client != nil {
		transport = m.client.Transport
	}
	return &http.Client{
		Timeout:   5 * time.Minute,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("blocked HTTPS to %s downgrade redirect", req.URL.Scheme)
			}
			if err := m.validateDownloadURL(req.URL.String()); err != nil {
				return fmt.Errorf("blocked redirect: %w", err)
			}
			return nil
		},
	}
}

func (m *Manager) fetchRelease(endpoint, wantAsset string) (latest, releaseURL, assetURL, checksumsURL string, err error) {
	noRedirectClient := *m.client
	noRedirectClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PhotoDew-Agent/"+m.currentVersion)

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return "", "", "", "", fmt.Errorf("check release: %w", err)
	}
	defer resp.Body.Close()

	// Fast, zero-rate-limit path: GitHub /releases/latest 302 redirect to /releases/tag/<tag>.
	if resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusTemporaryRedirect {
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		const marker = "/releases/tag/"
		if idx := strings.Index(loc, marker); idx > 0 {
			base := loc[:idx]
			tag := strings.TrimSpace(loc[idx+len(marker):])
			if q := strings.IndexAny(tag, "?#/"); q >= 0 {
				tag = tag[:q]
			}
			if tag != "" {
				latest = strings.TrimPrefix(tag, "v")
				releaseURL = base + marker + tag
				if wantAsset != "" {
					assetURL = base + "/releases/download/" + tag + "/" + wantAsset
				}
				checksumsURL = base + "/releases/download/" + tag + "/SHA256SUMS.txt"
				return latest, releaseURL, assetURL, checksumsURL, nil
			}
		}
		return "", "", "", "", fmt.Errorf("unexpected release redirect: %s", loc)
	}

	if resp.StatusCode != http.StatusOK {
		return "", "", "", "", fmt.Errorf("release API HTTP %d", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return "", "", "", "", fmt.Errorf("decode release: %w", err)
	}

	latest = strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	releaseURL = rel.HTMLURL
	for _, a := range rel.Assets {
		if a.Name == wantAsset {
			assetURL = a.BrowserDownloadURL
		}
		if a.Name == "SHA256SUMS.txt" {
			checksumsURL = a.BrowserDownloadURL
		}
	}
	return latest, releaseURL, assetURL, checksumsURL, nil
}

// Check queries GitHub Releases for a newer version. Uses a 1-hour cache unless force is true.
func (m *Manager) Check(force bool) (Status, error) {
	if m.overrideErr != nil {
		return m.Status(), m.overrideErr
	}
	m.mu.RLock()
	if !force && !m.lastChecked.IsZero() && time.Since(m.lastChecked) < time.Hour && (m.status.State == "idle" || m.status.State == "error") {
		st := m.status
		m.mu.RUnlock()
		return st, nil
	}
	if m.status.State == "downloading" || m.status.State == "verifying" || m.status.State == "installing" || m.status.State == "restarting" {
		st := m.status
		m.mu.RUnlock()
		return st, nil
	}
	m.mu.RUnlock()

	wantAsset := expectedAssetName(m.goos, m.goarch)
	latest, releaseURL, assetURL, checksumsURL, err := m.fetchRelease(m.releaseAPI, wantAsset)
	if err != nil && m.releaseAPI == DefaultLatestReleaseURL {
		// Fallback to GitHub web redirect if R2 mirror is temporarily unavailable.
		latest, releaseURL, assetURL, checksumsURL, err = m.fetchRelease(DefaultFallbackReleaseURL, wantAsset)
	}
	if err != nil {
		return m.Status(), err
	}

	avail := latest != "" && CompareSemver(m.currentVersion, latest) < 0 && assetURL != ""

	m.mu.Lock()
	m.lastChecked = time.Now()
	m.status = Status{
		CurrentVersion:  m.currentVersion,
		LatestVersion:   latest,
		UpdateAvailable: avail,
		ReleaseURL:      releaseURL,
		AssetName:       wantAsset,
		AssetURL:        assetURL,
		ChecksumsURL:    checksumsURL,
		State:           "idle",
		CheckedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	st := m.status
	m.mu.Unlock()
	return st, nil
}

func (m *Manager) setState(state, errMsg string) {
	m.mu.Lock()
	m.status.State = state
	m.status.Error = errMsg
	m.mu.Unlock()
}

// Apply downloads the verified release asset, verifies SHA-256 against SHA256SUMS.txt,
// and installs + relaunches the updated application asynchronously.
func (m *Manager) Apply() error {
	st, err := m.Check(false)
	if err != nil {
		return err
	}
	if !st.UpdateAvailable || st.AssetURL == "" {
		return errors.New("already up to date")
	}

	m.mu.Lock()
	if m.status.State == "downloading" || m.status.State == "verifying" || m.status.State == "installing" || m.status.State == "restarting" {
		m.mu.Unlock()
		return nil
	}
	m.status.State = "downloading"
	m.status.Error = ""
	m.mu.Unlock()

	go m.runApply(st)
	return nil
}

func (m *Manager) downloadAndVerify(st Status) (string, error) {
	if m.overrideErr != nil {
		return "", m.overrideErr
	}
	if st.AssetName == "" || filepath.Base(st.AssetName) != st.AssetName || strings.ContainsAny(st.AssetName, `/\`) {
		return "", errors.New("invalid update asset name")
	}
	if strings.TrimSpace(st.ChecksumsURL) == "" {
		return "", errors.New("checksums URL is required (fail-closed)")
	}
	if err := m.validateDownloadURL(st.ChecksumsURL); err != nil {
		return "", fmt.Errorf("checksums URL rejected: %w", err)
	}
	if err := m.validateDownloadURL(st.AssetURL); err != nil {
		return "", fmt.Errorf("asset URL rejected: %w", err)
	}

	dlClient := m.newDownloadClient()

	// 1. Fetch expected SHA-256 from SHA256SUMS.txt (strictly fail-closed)
	cResp, err := dlClient.Get(st.ChecksumsURL)
	if err != nil {
		return "", fmt.Errorf("fetch checksums: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(cResp.Body, 1<<20))
	cResp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read checksums: %w", readErr)
	}
	if cResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksums HTTP %d", cResp.StatusCode)
	}
	sums := parseSHA256Sums(string(body))
	expectedHash := sums[st.AssetName]
	if !isHexSHA256(expectedHash) {
		return "", fmt.Errorf("missing SHA-256 checksum entry for %s", st.AssetName)
	}

	// 2. Download installer asset to temp file
	resp, err := dlClient.Get(st.AssetURL)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download HTTP %d", resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp("", "photodew-agent-update-*")
	if err != nil {
		return "", err
	}
	assetPath := filepath.Join(tmpDir, st.AssetName)
	f, err := os.Create(assetPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, maxDownloadBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", fmt.Errorf("save update: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", closeErr
	}
	if n > maxDownloadBytes {
		_ = os.RemoveAll(tmpDir)
		return "", errors.New("update download exceeds size limit")
	}

	// 3. Verify SHA-256 checksum (fail-closed)
	m.setState("verifying", "")
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != expectedHash {
		_ = os.RemoveAll(tmpDir)
		return "", fmt.Errorf("checksum mismatch: expected %s, got %s", expectedHash[:12], actualHash[:12])
	}
	return assetPath, nil
}

func (m *Manager) runApply(st Status) {
	assetPath, err := m.downloadAndVerify(st)
	if err != nil {
		m.setState("error", err.Error())
		return
	}

	m.setState("installing", "")
	if err := m.installAndRelaunch(assetPath); err != nil {
		m.setState("error", err.Error())
		return
	}

	m.setState("restarting", "")
	m.mu.RLock()
	quit := m.onRequestQuit
	m.mu.RUnlock()
	if quit != nil {
		time.AfterFunc(400*time.Millisecond, quit)
	}
}

func resolveMacAppBundlePath() string {
	exe, err := os.Executable()
	if err == nil {
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			exe = resolved
		}
		// .../PhotoDew Agent.app/Contents/MacOS/photodew-agent -> .../PhotoDew Agent.app
		if idx := strings.Index(exe, ".app/"); idx > 0 {
			return exe[:idx+4]
		}
	}
	return "/Applications/PhotoDew Agent.app"
}

const macApplyScript = `set -eu
MOUNT_DIR="$1"
APP_PATH="$2"
TARGET="$3"
PID="$4"
DMG="$5"
CLEANUP_DIR="$6"

cleanup() {
  hdiutil detach "$MOUNT_DIR" -quiet 2>/dev/null || hdiutil detach -force "$MOUNT_DIR" -quiet 2>/dev/null || true
  rmdir "$MOUNT_DIR" 2>/dev/null || true
  if [ -n "$CLEANUP_DIR" ] && [ -d "$CLEANUP_DIR" ]; then
    rm -rf "$CLEANUP_DIR"
  fi
}
trap cleanup EXIT

hdiutil attach -nobrowse -readonly -quiet -mountpoint "$MOUNT_DIR" "$DMG"

i=0
while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done

if [ ! -d "$APP_PATH" ]; then
  exit 1
fi

NEW_PATH="${TARGET}.new"
BAK_PATH="${TARGET}.bak"
rm -rf "$NEW_PATH" "$BAK_PATH"
ditto "$APP_PATH" "$NEW_PATH"

if [ -e "$TARGET" ]; then
  mv "$TARGET" "$BAK_PATH"
fi
if ! mv "$NEW_PATH" "$TARGET"; then
  if [ -e "$BAK_PATH" ] && [ ! -e "$TARGET" ]; then
    mv "$BAK_PATH" "$TARGET" || true
  fi
  rm -rf "$NEW_PATH"
  exit 1
fi
rm -rf "$BAK_PATH"
open -n "$TARGET"
`

const linuxApplyScript = `set -eu
PID="$1"
NEW_BIN="$2"
TARGET_EXE="$3"
CLEANUP_DIR="$4"

i=0
while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done
mv -f "$NEW_BIN" "$TARGET_EXE"
chmod +x "$TARGET_EXE"
nohup "$TARGET_EXE" >/dev/null 2>&1 &
if [ -n "$CLEANUP_DIR" ] && [ -d "$CLEANUP_DIR" ]; then
  rm -rf "$CLEANUP_DIR"
fi
`

func buildMacUpdateCommand(mountDir, appPath, targetPath string, pid int, dmgPath, cleanupDir string) *exec.Cmd {
	return exec.Command("/bin/sh", "-c", macApplyScript, "--",
		mountDir, appPath, targetPath, strconv.Itoa(pid), dmgPath, cleanupDir)
}

func buildLinuxUpdateCommand(pid int, newBin, targetExe, cleanupDir string) *exec.Cmd {
	return exec.Command("/bin/sh", "-c", linuxApplyScript, "--",
		strconv.Itoa(pid), newBin, targetExe, cleanupDir)
}

func (m *Manager) installAndRelaunch(assetPath string) error {
	switch m.goos {
	case "darwin":
		targetApp := resolveMacAppBundlePath()
		mountDir, err := os.MkdirTemp("", "photodew-upd-*")
		if err != nil {
			return err
		}
		appPath := filepath.Join(mountDir, "PhotoDew Agent.app")
		cmd := buildMacUpdateCommand(mountDir, appPath, targetApp, os.Getpid(), assetPath, filepath.Dir(assetPath))
		return cmd.Start()

	case "windows":
		cmd := exec.Command(assetPath, "/SILENT", "/CLOSEAPPLICATIONS", "/RESTARTAPPLICATIONS")
		return cmd.Start()

	default:
		// Linux: extract new binary over current executable if writable, then relaunch.
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		extractDir := filepath.Dir(assetPath)
		if out, err := exec.Command("tar", "-xzf", assetPath, "-C", extractDir).CombinedOutput(); err != nil {
			return fmt.Errorf("extract tar.gz: %s (%w)", string(out), err)
		}
		newBin := filepath.Join(extractDir, "photodew-agent")
		if _, err := os.Stat(newBin); err != nil {
			return fmt.Errorf("missing binary in archive: %w", err)
		}
		cmd := buildLinuxUpdateCommand(os.Getpid(), newBin, exe, extractDir)
		return cmd.Start()
	}
}
