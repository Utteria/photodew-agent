// SPDX-License-Identifier: MIT
package catalog

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/image/font/sfnt"
)

const (
	maxImportSingleFileBytes = 40 << 20  // 40 MB per font file
	maxImportZipBytes        = 120 << 20 // 120 MB per zip archive
	maxImportZipEntries      = 64
)

type ImportResult struct {
	InstalledFiles []string `json:"installedFiles"`
	Families       []string `json:"families"`
	SkippedCount   int      `json:"skippedCount"`
}

type RecentDownloadItem struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	SizeBytes  int64  `json:"sizeBytes"`
	ModifiedAt string `json:"modifiedAt"`
}

func sanitizeImportName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), ".-_")
	if out == "" {
		return "font.ttf"
	}
	return out
}

func inspectSFNTFamily(data []byte, fallback string) (string, error) {
	parsed, err := sfnt.Parse(data)
	if err != nil {
		return "", err
	}
	var buf sfnt.Buffer
	if fam, err := parsed.Name(&buf, sfnt.NameIDTypographicFamily); err == nil && strings.TrimSpace(fam) != "" {
		return strings.TrimSpace(fam), nil
	}
	if fam, err := parsed.Name(&buf, sfnt.NameIDFamily); err == nil && strings.TrimSpace(fam) != "" {
		return strings.TrimSpace(fam), nil
	}
	return fallback, nil
}

// ImportFontBytes validates and installs a user-supplied font file (.ttf/.otf)
// or a .zip archive containing font files into the user's OS font directory.
func (m *Manager) ImportFontBytes(filename string, data []byte) (ImportResult, error) {
	if len(data) == 0 {
		return ImportResult{}, errors.New("empty font file")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".zip" {
		if len(data) > maxImportZipBytes {
			return ImportResult{}, errors.New("zip archive exceeds 120 MB limit")
		}
		return m.importZipBytes(data)
	}
	if ext != ".ttf" && ext != ".otf" {
		return ImportResult{}, errors.New("unsupported file type (use .ttf, .otf, or .zip)")
	}
	if len(data) > maxImportSingleFileBytes {
		return ImportResult{}, errors.New("font file exceeds 40 MB limit")
	}

	m.installMu.Lock()
	defer m.installMu.Unlock()

	return m.writeValidatedFonts([]namedFontBlob{{name: filename, data: data}})
}

// ImportLocalFile reads a local .ttf/.otf/.zip file (e.g. from ~/Downloads)
// and installs validated fonts into the user's OS font directory.
func (m *Manager) ImportLocalFile(fullPath string) (ImportResult, error) {
	cleaned := filepath.Clean(strings.TrimSpace(fullPath))
	if cleaned == "" {
		return ImportResult{}, errors.New("empty file path")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return ImportResult{}, err
	}
	if info.IsDir() {
		return ImportResult{}, errors.New("path is a directory, not a font file")
	}
	if info.Size() > maxImportZipBytes {
		return ImportResult{}, errors.New("file exceeds 120 MB limit")
	}
	data, err := os.ReadFile(cleaned)
	if err != nil {
		return ImportResult{}, err
	}
	return m.ImportFontBytes(filepath.Base(cleaned), data)
}

type namedFontBlob struct {
	name string
	data []byte
}

func (m *Manager) importZipBytes(zipData []byte) (ImportResult, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return ImportResult{}, fmt.Errorf("invalid zip archive: %w", err)
	}

	blobs := make([]namedFontBlob, 0, 8)
	skipped := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		// Guard against macOS __MACOSX resource forks and zip-slip paths.
		cleanName := filepath.Clean(f.Name)
		if strings.HasPrefix(cleanName, "..") || strings.Contains(cleanName, "__MACOSX") {
			continue
		}
		base := filepath.Base(cleanName)
		if strings.HasPrefix(base, ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(base))
		if ext != ".ttf" && ext != ".otf" {
			continue
		}
		if len(blobs) >= maxImportZipEntries {
			skipped++
			continue
		}
		rc, openErr := f.Open()
		if openErr != nil {
			skipped++
			continue
		}
		buf, readErr := io.ReadAll(io.LimitReader(rc, maxImportSingleFileBytes+1))
		rc.Close()
		if readErr != nil || len(buf) == 0 || len(buf) > maxImportSingleFileBytes {
			skipped++
			continue
		}
		blobs = append(blobs, namedFontBlob{name: base, data: buf})
	}

	if len(blobs) == 0 {
		return ImportResult{}, errors.New("no valid .ttf or .otf fonts found inside zip archive")
	}

	m.installMu.Lock()
	defer m.installMu.Unlock()

	res, err := m.writeValidatedFonts(blobs)
	res.SkippedCount += skipped
	return res, err
}

func (m *Manager) writeValidatedFonts(blobs []namedFontBlob) (ImportResult, error) {
	destDir := filepath.Join(m.installRoot, "imported")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return ImportResult{}, fmt.Errorf("create import directory: %w", err)
	}

	res := ImportResult{
		InstalledFiles: make([]string, 0, len(blobs)),
		Families:       make([]string, 0, len(blobs)),
	}
	seenFamily := make(map[string]struct{})

	for _, b := range blobs {
		safeName := sanitizeImportName(b.name)
		fallbackFamily := strings.TrimSuffix(safeName, filepath.Ext(safeName))
		family, err := inspectSFNTFamily(b.data, fallbackFamily)
		if err != nil {
			res.SkippedCount++
			continue
		}
		fullPath := filepath.Join(destDir, safeName)
		if err := os.WriteFile(fullPath, b.data, 0o644); err != nil {
			return res, fmt.Errorf("write imported font %s: %w", safeName, err)
		}
		registerUserFontOS(fmt.Sprintf("%s (PhotoDew Imported)", family), fullPath)
		res.InstalledFiles = append(res.InstalledFiles, fullPath)
		if _, ok := seenFamily[family]; !ok {
			seenFamily[family] = struct{}{}
			res.Families = append(res.Families, family)
		}
	}

	if len(res.InstalledFiles) == 0 {
		return res, errors.New("no valid OpenType/TrueType font binaries found")
	}

	refreshOSFontCache()
	sort.Strings(res.Families)
	return res, nil
}

// RecentDownloadedFonts lists .ttf/.otf/.zip files modified within maxAge inside
// the user's Downloads directory (read-only local inspection, zero network upload).
func RecentDownloadedFonts(downloadsDir string, maxAge time.Duration) []RecentDownloadItem {
	if strings.TrimSpace(downloadsDir) == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return nil
		}
		downloadsDir = filepath.Join(home, "Downloads")
	}
	entries, err := os.ReadDir(downloadsDir)
	if err != nil {
		return nil
	}
	cutoff := time.Now().Add(-maxAge)
	out := make([]RecentDownloadItem, 0, 4)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".ttf" && ext != ".otf" && ext != ".zip" {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.ModTime().Before(cutoff) || info.Size() == 0 || info.Size() > maxImportZipBytes {
			continue
		}
		out = append(out, RecentDownloadItem{
			Name:       entry.Name(),
			Path:       filepath.Join(downloadsDir, entry.Name()),
			SizeBytes:  info.Size(),
			ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModifiedAt > out[j].ModifiedAt
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}
