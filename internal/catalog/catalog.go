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
	ID          string   `json:"id"`
	Family      string   `json:"family"`
	License     string   `json:"license"`
	Files       []string `json:"files"`
	InstalledAt string   `json:"installedAt"`
}

type Manager struct {
	mu          sync.RWMutex
	mirrorBase  string
	installRoot string
	recordPath  string
	client      *http.Client
	cached      *CatalogResponse
	cachedAt    time.Time
	installed   map[string]InstalledRecord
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
	if strings.TrimSpace(mirrorBase) == "" {
		mirrorBase = DefaultMirrorBase
	}
	m := &Manager{
		mirrorBase:  strings.TrimRight(mirrorBase, "/"),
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
	m.installed = records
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
	id = strings.TrimSpace(id)
	if !safeIDPattern.MatchString(id) {
		return InstalledRecord{}, errors.New("invalid font id")
	}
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

	destDir := filepath.Join(m.installRoot, id)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return InstalledRecord{}, fmt.Errorf("create font directory: %w", err)
	}

	weights := pickInstallWeights(target.Weights)
	installedFiles := make([]string, 0, len(weights))

	for _, w := range weights {
		dlURL := fmt.Sprintf("%s/download/%s/%d.ttf?family=%s", m.mirrorBase, id, w, url.QueryEscape(target.Family))
		resp, err := m.client.Get(dlURL)
		if err != nil {
			return InstalledRecord{}, fmt.Errorf("download weight %d: %w", w, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 40<<20))
		resp.Body.Close()
		if readErr != nil {
			return InstalledRecord{}, fmt.Errorf("read weight %d: %w", w, readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return InstalledRecord{}, fmt.Errorf("mirror returned HTTP %d for weight %d", resp.StatusCode, w)
		}

		// Verify SHA-256 if provided by mirror
		if expected := strings.TrimSpace(resp.Header.Get("X-Font-SHA256")); expected != "" {
			sum := sha256.Sum256(body)
			if hex.EncodeToString(sum[:]) != strings.ToLower(expected) {
				return InstalledRecord{}, errors.New("font checksum mismatch")
			}
		}

		// Verify valid SFNT font binary before writing to OS font directory
		if _, err := sfnt.Parse(body); err != nil {
			return InstalledRecord{}, fmt.Errorf("invalid font binary: %w", err)
		}

		fileName := fmt.Sprintf("%s-%d.ttf", id, w)
		fullPath := filepath.Join(destDir, fileName)
		if err := os.WriteFile(fullPath, body, 0o644); err != nil {
			return InstalledRecord{}, fmt.Errorf("write font file: %w", err)
		}
		installedFiles = append(installedFiles, fullPath)
		registerUserFontOS(fmt.Sprintf("%s %d (PhotoDew)", target.Family, w), fullPath)
	}

	// Write license notice alongside installed fonts
	licenseNote := fmt.Sprintf("Font: %s (%s)\nLicense: %s (Free for Commercial Use)\nInstalled via PhotoDew Agent from %s\n",
		target.Family, target.ID, target.License, m.mirrorBase)
	_ = os.WriteFile(filepath.Join(destDir, "LICENSE.txt"), []byte(licenseNote), 0o644)

	refreshOSFontCache()

	rec := InstalledRecord{
		ID:          target.ID,
		Family:      target.Family,
		License:     target.License,
		Files:       installedFiles,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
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
	m.mu.Lock()
	rec, ok := m.installed[id]
	delete(m.installed, id)
	m.saveInstalledLocked()
	m.mu.Unlock()

	if ok {
		for _, f := range rec.Files {
			unregisterUserFontOS(filepath.Base(f))
		}
	}
	destDir := filepath.Join(m.installRoot, id)
	if err := os.RemoveAll(destDir); err != nil {
		return err
	}
	refreshOSFontCache()
	return nil
}
