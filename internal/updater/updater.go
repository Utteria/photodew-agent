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

type Manager struct {
	mu             sync.RWMutex
	currentVersion string
	releaseAPI     string
	client         *http.Client
	status         Status
	lastChecked    time.Time
	onRequestQuit  func()
	goos           string
	goarch         string
}

func NewManager(currentVersion string) *Manager {
	return &Manager{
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

func parseSHA256Sums(text string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && len(fields[0]) == 64 {
			out[fields[1]] = strings.ToLower(fields[0])
		}
	}
	return out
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
	m.mu.RLock()
	if !force && !m.lastChecked.IsZero() && time.Since(m.lastChecked) < time.Hour && m.status.State == "idle" {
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
	dlClient := &http.Client{Timeout: 5 * time.Minute}

	// 1. Fetch expected SHA-256 if SHA256SUMS.txt is published
	var expectedHash string
	if st.ChecksumsURL != "" {
		if cResp, err := dlClient.Get(st.ChecksumsURL); err == nil {
			body, _ := io.ReadAll(io.LimitReader(cResp.Body, 1<<20))
			cResp.Body.Close()
			if cResp.StatusCode == http.StatusOK {
				sums := parseSHA256Sums(string(body))
				expectedHash = sums[st.AssetName]
			}
		}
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
		return "", err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, maxDownloadBytes))
	closeErr := f.Close()
	if copyErr != nil {
		return "", fmt.Errorf("save update: %w", copyErr)
	}
	if closeErr != nil {
		return "", closeErr
	}

	// 3. Verify SHA-256 checksum
	m.setState("verifying", "")
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if expectedHash != "" && actualHash != expectedHash {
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

func (m *Manager) installAndRelaunch(assetPath string) error {
	switch m.goos {
	case "darwin":
		targetApp := resolveMacAppBundlePath()
		pid := os.Getpid()
		scriptPath := filepath.Join(filepath.Dir(assetPath), "apply-update.sh")
		script := fmt.Sprintf(`#!/bin/sh
set -e
PID=%d
DMG=%q
TARGET=%q
MOUNT_DIR="$(mktemp -d /tmp/photodew-upd-XXXXXX)"
hdiutil attach -nobrowse -readonly -quiet -mountpoint "$MOUNT_DIR" "$DMG"
# Wait for current process to exit (up to 15s)
i=0
while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done
if [ -d "$MOUNT_DIR/PhotoDew Agent.app" ]; then
  rm -rf "$TARGET"
  ditto "$MOUNT_DIR/PhotoDew Agent.app" "$TARGET"
fi
hdiutil detach "$MOUNT_DIR" -quiet || hdiutil detach -force "$MOUNT_DIR" -quiet || true
rmdir "$MOUNT_DIR" 2>/dev/null || true
open -n "$TARGET"
rm -rf %q
`, pid, assetPath, targetApp, filepath.Dir(assetPath))
		if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
			return err
		}
		cmd := exec.Command("/bin/sh", scriptPath)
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
		scriptPath := filepath.Join(extractDir, "apply-update.sh")
		script := fmt.Sprintf(`#!/bin/sh
set -e
PID=%d
i=0
while kill -0 "$PID" 2>/dev/null && [ "$i" -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done
mv -f %q %q
chmod +x %q
nohup %q >/dev/null 2>&1 &
rm -rf %q
`, os.Getpid(), newBin, exe, exe, exe, extractDir)
		if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
			return err
		}
		return exec.Command("/bin/sh", scriptPath).Start()
	}
}
