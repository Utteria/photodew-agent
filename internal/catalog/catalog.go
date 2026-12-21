// SPDX-License-Identifier: MIT
package catalog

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
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font/sfnt"
)

const DefaultMirrorBase = "https://fonts.photodew.com"

var safeIDPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

type CatalogFont struct {
	ID       string   `json:"id"`
	Family   string   `json:"family"`
	Category string   `json:"category"`
	Scripts  []string `json:"scripts"`
	Weights  []int    `json:"weights"`
	Variable bool     `json:"variable"`
	License  string   `json:"license"`
	Rank     int      `json:"rank"`
}

type CatalogResponse struct {
	Version    int           `json:"version"`
	UpdatedAt  string        `json:"updatedAt"`
	Total      int           `json:"total"`
	MirrorBase string        `json:"mirrorBase"`
	Fonts      []CatalogFont `json:"fonts"`
}

type InstalledRecord struct {
	ID            string   `json:"id"`
	Family        string   `json:"family"`
	License       string   `json:"license"`
	Files         []string `json:"files"`
	RegistryNames []string `json:"registryNames,omitempty"`
	InstalledAt   string   `json:"installedAt"`
}

type Manager struct {
	mu               sync.RWMutex
	installMu        sync.Mutex
	mirrorBase       string
	overrideErr      error
	installRoot      string
	recordPath       string
	client           *http.Client
	cached           *CatalogResponse
	cachedAt         time.Time
	cachedOfficial   []OfficialFont
	cachedOfficialAt time.Time
	installed        map[string]InstalledRecord
}

func validateLoopbackOverrideURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid loopback mirror URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return "", fmt.Errorf("loopback mirror override requires http scheme, got %q", u.Scheme)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("loopback mirror override must not include userinfo, query, or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" {
		return "", fmt.Errorf("loopback mirror override rejected non-loopback host %q", host)
	}
	portStr := u.Port()
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", fmt.Errorf("loopback mirror override requires explicit valid port, got %q", portStr)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func defaultInstallRoot() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Fonts", "PhotoDew")
	case "windows":
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			return filepath.Join(localApp, "Microsoft", "Windows", "Fonts", "PhotoDew")
		}
		return filepath.Join(home, "AppData", "Local", "Microsoft", "Windows", "Fonts", "PhotoDew")
	default:
		return filepath.Join(home, ".local", "share", "fonts", "photodew")
	}
}

func defaultRecordPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "photodew-agent", "installed-fonts.json")
}

func NewManager(mirrorBase string) *Manager {
	trimmed := strings.TrimRight(strings.TrimSpace(mirrorBase), "/")
	if trimmed == "" {
		trimmed = DefaultMirrorBase
	}
	var overrideErr error
	if trimmed == DefaultMirrorBase {
		if envURL := strings.TrimSpace(os.Getenv("PHOTODEW_CATALOG_MIRROR_URL")); envURL != "" {
			if validated, err := validateLoopbackOverrideURL(envURL); err != nil {
				overrideErr = fmt.Errorf("PHOTODEW_CATALOG_MIRROR_URL: %w", err)
			} else {
				trimmed = validated
			}
		}
	}
	m := &Manager{
		mirrorBase:  trimmed,
		overrideErr: overrideErr,
		installRoot: defaultInstallRoot(),
		recordPath:  defaultRecordPath(),
		client:      &http.Client{Timeout: 45 * time.Second},
		installed:   make(map[string]InstalledRecord),
	}
	m.loadInstalled()
	return m
}

func (m *Manager) loadInstalled() {
	if m.recordPath == "" {
		return
	}
	data, err := os.ReadFile(m.recordPath)
	if err != nil {
		return
	}
	var records map[string]InstalledRecord
	if err := json.Unmarshal(data, &records); err != nil || records == nil {
		return
	}
	// Prune records whose font files were manually deleted from disk.
	pruned := false
	for id, rec := range records {
		anyExists := false
		for _, f := range rec.Files {
			if _, statErr := os.Stat(f); statErr == nil {
				anyExists = true
				break
			}
		}
		if len(rec.Files) > 0 && !anyExists {
			delete(records, id)
			pruned = true
		}
	}
	m.installed = records
	if pruned {
		m.saveInstalledLocked()
	}
}

func (m *Manager) saveInstalledLocked() {
	if m.recordPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.recordPath), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(m.installed, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(m.recordPath, data, 0o600)
}

func (m *Manager) InstalledIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.installed))
	for id := range m.installed {
		out = append(out, id)
	}
	return out
}

func (m *Manager) FetchCatalog(force bool) (*CatalogResponse, error) {
	if m.overrideErr != nil {
		return nil, m.overrideErr
	}
	m.mu.RLock()
	if !force && m.cached != nil && time.Since(m.cachedAt) < 6*time.Hour {
		c := m.cached
		m.mu.RUnlock()
		return c, nil
	}
	m.mu.RUnlock()

	resp, err := m.client.Get(m.mirrorBase + "/catalog.json")
	if err != nil {
		return nil, fmt.Errorf("fetch catalog: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog HTTP %d", resp.StatusCode)
	}
	var cat CatalogResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&cat); err != nil {
		return nil, fmt.Errorf("decode catalog: %w", err)
	}
	if cat.MirrorBase == "" {
		cat.MirrorBase = m.mirrorBase
	}
	m.mu.Lock()
	m.cached = &cat
	m.cachedAt = time.Now()
	m.mu.Unlock()
	return &cat, nil
}

// FetchOfficialFonts fetches the cloud-updated Tier-2 Official Commercial-Free directory
// from mirrorBase/official.json, falling back gracefully to CuratedOfficialFonts() when offline.
func (m *Manager) FetchOfficialFonts(force bool) []OfficialFont {
	if m.overrideErr != nil {
		return CuratedOfficialFonts()
	}
	m.mu.RLock()
	if !force && len(m.cachedOfficial) > 0 && time.Since(m.cachedOfficialAt) < 6*time.Hour {
		out := make([]OfficialFont, len(m.cachedOfficial))
		copy(out, m.cachedOfficial)
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	resp, err := m.client.Get(m.mirrorBase + "/official.json")
	if err != nil {
		return CuratedOfficialFonts()
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return CuratedOfficialFonts()
	}
	var payload struct {
		Fonts []OfficialFont `json:"fonts"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil || len(payload.Fonts) == 0 {
		return CuratedOfficialFonts()
	}
	m.mu.Lock()
	m.cachedOfficial = payload.Fonts
	m.cachedOfficialAt = time.Now()
	m.mu.Unlock()
	return payload.Fonts
}

func pickInstallWeights(weights []int) []int {
	if len(weights) == 0 {
		return []int{400}
	}
	has400 := false
	has700 := false
	for _, w := range weights {
		if w == 400 {
			has400 = true
		}
		if w == 700 {
			has700 = true
		}
	}
	out := make([]int, 0, 2)
	if has400 {
		out = append(out, 400)
	} else {
		out = append(out, weights[0])
	}
	if has700 && out[0] != 700 {
		out = append(out, 700)
	}
	return out
}

func (m *Manager) Install(id string) (InstalledRecord, error) {
	if m.overrideErr != nil {
		return InstalledRecord{}, m.overrideErr
	}
	id = strings.TrimSpace(id)
	if !safeIDPattern.MatchString(id) {
		return InstalledRecord{}, errors.New("invalid font id")
	}

	m.installMu.Lock()
	defer m.installMu.Unlock()

	cat, err := m.FetchCatalog(false)
	if err != nil {
		return InstalledRecord{}, err
	}
	var target *CatalogFont
	for i := range cat.Fonts {
		if cat.Fonts[i].ID == id {
			target = &cat.Fonts[i]
			break
		}
	}
	if target == nil {
		return InstalledRecord{}, fmt.Errorf("font %q not found in catalog", id)
	}

	if err := os.MkdirAll(m.installRoot, 0o755); err != nil {
		return InstalledRecord{}, fmt.Errorf("create font root: %w", err)
	}

	destDir := filepath.Join(m.installRoot, id)
	tmpDir := filepath.Join(m.installRoot, "."+id+".tmp")
	_ = os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return InstalledRecord{}, fmt.Errorf("create temp font directory: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	weights := pickInstallWeights(target.Weights)
	type downloadedWeight struct {
		weight   int
		fileName string
	}
	downloaded := make([]downloadedWeight, 0, len(weights))
	var firstErr error

	for idx, w := range weights {
		dlURL := fmt.Sprintf("%s/download/%s/%d.ttf?family=%s", m.mirrorBase, id, w, url.QueryEscape(target.Family))
		resp, err := m.client.Get(dlURL)
		if err != nil {
			if idx == 0 {
				return InstalledRecord{}, fmt.Errorf("download weight %d: %w", w, err)
			}
			firstErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 40<<20))
		resp.Body.Close()
		if readErr != nil {
			if idx == 0 {
				return InstalledRecord{}, fmt.Errorf("read weight %d: %w", w, readErr)
			}
			firstErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			// Tolerate missing secondary weights (e.g. 700) when primary weight succeeded.
			if idx > 0 && len(downloaded) > 0 {
				continue
			}
			return InstalledRecord{}, fmt.Errorf("mirror returned HTTP %d for weight %d", resp.StatusCode, w)
		}

		// Require and verify X-Font-SHA256 header from mirror (fail-closed)
		expected := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Font-SHA256")))
		if len(expected) != 64 {
			return InstalledRecord{}, errors.New("missing or invalid X-Font-SHA256 header")
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != expected {
			return InstalledRecord{}, errors.New("font checksum mismatch")
		}

		// Verify valid SFNT font binary before writing to OS font directory
		if _, err := sfnt.Parse(body); err != nil {
			return InstalledRecord{}, fmt.Errorf("invalid font binary: %w", err)
		}

		fileName := fmt.Sprintf("%s-%d.ttf", id, w)
		if err := os.WriteFile(filepath.Join(tmpDir, fileName), body, 0o644); err != nil {
			return InstalledRecord{}, fmt.Errorf("write font file: %w", err)
		}
		downloaded = append(downloaded, downloadedWeight{weight: w, fileName: fileName})
	}

	if len(downloaded) == 0 {
		if firstErr != nil {
			return InstalledRecord{}, firstErr
		}
		return InstalledRecord{}, errors.New("no font weights installed")
	}

	// Write license notice alongside installed fonts
	licenseNote := fmt.Sprintf("Font: %s (%s)\nLicense: %s (Free for Commercial Use)\nInstalled via PhotoDew Agent from %s\n",
		target.Family, target.ID, target.License, m.mirrorBase)
	_ = os.WriteFile(filepath.Join(tmpDir, "LICENSE.txt"), []byte(licenseNote), 0o644)

	_ = os.RemoveAll(destDir)
	if err := os.Rename(tmpDir, destDir); err != nil {
		return InstalledRecord{}, fmt.Errorf("commit font directory: %w", err)
	}
	committed = true

	installedFiles := make([]string, 0, len(downloaded))
	registryNames := make([]string, 0, len(downloaded))
	for _, item := range downloaded {
		fullPath := filepath.Join(destDir, item.fileName)
		installedFiles = append(installedFiles, fullPath)
		regName := fmt.Sprintf("%s %d (PhotoDew)", target.Family, item.weight)
		registryNames = append(registryNames, regName)
		registerUserFontOS(regName, fullPath)
	}

	refreshOSFontCache()

	rec := InstalledRecord{
		ID:            target.ID,
		Family:        target.Family,
		License:       target.License,
		Files:         installedFiles,
		RegistryNames: registryNames,
		InstalledAt:   time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Lock()
	m.installed[id] = rec
	m.saveInstalledLocked()
	m.mu.Unlock()
	return rec, nil
}

func (m *Manager) Uninstall(id string) error {
	id = strings.TrimSpace(id)
	if !safeIDPattern.MatchString(id) {
		return errors.New("invalid font id")
	}
	m.installMu.Lock()
	defer m.installMu.Unlock()

	m.mu.Lock()
	rec, ok := m.installed[id]
	delete(m.installed, id)
	m.saveInstalledLocked()
	m.mu.Unlock()

	if ok {
		for _, regName := range rec.RegistryNames {
			unregisterUserFontOS(regName)
		}
		for _, f := range rec.Files {
			_ = os.Remove(f)
		}
	}
	destDir := filepath.Join(m.installRoot, id)
	if err := os.RemoveAll(destDir); err != nil {
		return err
	}
	refreshOSFontCache()
	return nil
}
