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
	maxImportSingleFileBytes   = 80 << 20   // 80 MB per font file (covers large CJK L3 / variable fonts)
	maxImportZipExtractedBytes = 256 << 20  // 256 MiB total extracted byte cap per zip archive
	maxImportZipBytes          = 1536 << 20 // 1.5 GB per zip archive (covers full corporate CJK font packs)
	maxImportUploadBytes       = 512 << 20  // 512 MB max multipart upload over loopback
	maxImportZipEntries        = 128
)

type ImportResult struct {
	InstalledFiles []string `json:"installedFiles"`
	Families       []string `json:"families"`
	RecordIDs      []string `json:"recordIds,omitempty"`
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
			return ImportResult{}, errors.New("zip archive exceeds size limit")
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return ImportResult{}, fmt.Errorf("invalid zip archive: %w", err)
		}
		return m.importZipReader(zr)
	}
	if ext != ".ttf" && ext != ".otf" {
		return ImportResult{}, errors.New("unsupported file type (use .ttf, .otf, or .zip)")
	}
	if len(data) > maxImportSingleFileBytes {
		return ImportResult{}, errors.New("font file exceeds 80 MB limit")
	}

	m.installMu.Lock()
	defer m.installMu.Unlock()

	return m.writeValidatedFonts([]namedFontBlob{{name: filename, data: data}})
}

// ImportLocalFile streams a local .ttf/.otf/.zip file (e.g. from ~/Downloads)
// without loading huge archives wholly into RAM, and installs validated fonts
// into the user's OS font directory.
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
		return ImportResult{}, errors.New("file exceeds 1.5 GB limit")
	}
	ext := strings.ToLower(filepath.Ext(cleaned))
	if ext == ".zip" {
		rc, err := zip.OpenReader(cleaned)
		if err != nil {
			return ImportResult{}, fmt.Errorf("invalid zip archive: %w", err)
		}
		defer rc.Close()
		return m.importZipReader(&rc.Reader)
	}
	if info.Size() > maxImportSingleFileBytes {
		return ImportResult{}, errors.New("font file exceeds 80 MB limit")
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

func isValidZipFontEntry(f *zip.File) (base string, ext string, ok bool) {
	if f.FileInfo().IsDir() {
		return "", "", false
	}
	cleanName := filepath.Clean(f.Name)
	if strings.HasPrefix(cleanName, "..") || strings.Contains(cleanName, "__MACOSX") {
		return "", "", false
	}
	base = filepath.Base(cleanName)
	if strings.HasPrefix(base, ".") {
		return "", "", false
	}
	ext = strings.ToLower(filepath.Ext(base))
	if ext != ".ttf" && ext != ".otf" {
		return "", "", false
	}
	return base, ext, true
}

func importedRegistryName(family, safeName string) string {
	stem := strings.TrimSuffix(safeName, filepath.Ext(safeName))
	if stem == "" || strings.EqualFold(stem, family) {
		return fmt.Sprintf("%s (PhotoDew Imported)", family)
	}
	return fmt.Sprintf("%s - %s (PhotoDew Imported)", family, stem)
}

func importedRecordID(family string) string {
	var b strings.Builder
	b.WriteString("imported-")
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(family)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteRune('-')
				lastDash = true
			}
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "imported" || !safeIDPattern.MatchString(out) {
		return "imported-font"
	}
	return out
}

func (m *Manager) recordImportedFonts(familyFiles map[string][]string, familyRegs map[string][]string) []string {
	if len(familyFiles) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.installed == nil {
		m.installed = make(map[string]InstalledRecord)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	ids := make([]string, 0, len(familyFiles))
	for family, files := range familyFiles {
		id := importedRecordID(family)
		rec := m.installed[id]
		if rec.ID == "" {
			rec = InstalledRecord{
				ID:          id,
				Family:      family,
				License:     "Local Import",
				InstalledAt: now,
			}
		} else {
			rec.InstalledAt = now
		}
		fileSet := make(map[string]struct{}, len(rec.Files))
		for _, f := range rec.Files {
			fileSet[f] = struct{}{}
		}
		for _, f := range files {
			if _, exists := fileSet[f]; !exists {
				rec.Files = append(rec.Files, f)
				fileSet[f] = struct{}{}
			}
		}
		regSet := make(map[string]struct{}, len(rec.RegistryNames))
		for _, r := range rec.RegistryNames {
			regSet[r] = struct{}{}
		}
		for _, r := range familyRegs[family] {
			if _, exists := regSet[r]; !exists {
				rec.RegistryNames = append(rec.RegistryNames, r)
				regSet[r] = struct{}{}
			}
		}
		m.installed[id] = rec
		ids = append(ids, id)
	}
	m.saveInstalledLocked()
	sort.Strings(ids)
	return ids
}

func (m *Manager) importZipReader(zr *zip.Reader) (ImportResult, error) {
	// Deduplicate same stem when a corporate pack bundles both .ttf and .otf (prefer .ttf).
	selected := make(map[string]*zip.File)
	order := make([]string, 0, 16)
	for _, f := range zr.File {
		base, ext, ok := isValidZipFontEntry(f)
		if !ok {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(base, ext))
		if existing, exists := selected[stem]; exists {
			existingExt := strings.ToLower(filepath.Ext(filepath.Base(existing.Name)))
			if ext == ".ttf" && existingExt != ".ttf" {
				selected[stem] = f
			}
			continue
		}
		selected[stem] = f
		order = append(order, stem)
	}

	if len(order) == 0 {
		return ImportResult{}, errors.New("no valid .ttf or .otf fonts found inside zip archive")
	}

	m.installMu.Lock()
	defer m.installMu.Unlock()

	destDir := filepath.Join(m.installRoot, "imported")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return ImportResult{}, fmt.Errorf("create import directory: %w", err)
	}

	res := ImportResult{
		InstalledFiles: make([]string, 0, len(order)),
		Families:       make([]string, 0, 4),
	}
	seenFamily := make(map[string]struct{})
	familyFiles := make(map[string][]string)
	familyRegs := make(map[string][]string)
	var totalExtracted int64

	cleanupPartial := func() {
		for _, p := range res.InstalledFiles {
			_ = os.Remove(p)
		}
		res.InstalledFiles = nil
		res.Families = nil
	}

	for idx, stem := range order {
		if idx >= maxImportZipEntries {
			res.SkippedCount++
			continue
		}
		remaining := int64(maxImportZipExtractedBytes) - totalExtracted
		if remaining <= 0 {
			cleanupPartial()
			return ImportResult{}, errors.New("zip archive exceeds 256 MiB total extracted size limit")
		}
		f := selected[stem]
		rc, openErr := f.Open()
		if openErr != nil {
			res.SkippedCount++
			continue
		}
		readLimit := int64(maxImportSingleFileBytes)
		if remaining < readLimit {
			readLimit = remaining
		}
		buf, readErr := io.ReadAll(io.LimitReader(rc, readLimit+1))
		rc.Close()
		if readErr != nil || len(buf) == 0 {
			res.SkippedCount++
			continue
		}
		if int64(len(buf)) > remaining {
			cleanupPartial()
			return ImportResult{}, errors.New("zip archive exceeds 256 MiB total extracted size limit")
		}
		totalExtracted += int64(len(buf))
		if len(buf) > maxImportSingleFileBytes {
			res.SkippedCount++
			continue
		}

		safeName := sanitizeImportName(filepath.Base(f.Name))
		fallbackFamily := strings.TrimSuffix(safeName, filepath.Ext(safeName))
		family, err := inspectSFNTFamily(buf, fallbackFamily)
		if err != nil {
			res.SkippedCount++
			continue
		}
		fullPath := filepath.Join(destDir, safeName)
		if err := os.WriteFile(fullPath, buf, 0o644); err != nil {
			return res, fmt.Errorf("write imported font %s: %w", safeName, err)
		}
		regName := importedRegistryName(family, safeName)
		registerUserFontOS(regName, fullPath)
		res.InstalledFiles = append(res.InstalledFiles, fullPath)
		familyFiles[family] = append(familyFiles[family], fullPath)
		familyRegs[family] = append(familyRegs[family], regName)
		if _, ok := seenFamily[family]; !ok {
			seenFamily[family] = struct{}{}
			res.Families = append(res.Families, family)
		}
	}

	if len(res.InstalledFiles) == 0 {
		return res, errors.New("no valid OpenType/TrueType font binaries found")
	}

	res.RecordIDs = m.recordImportedFonts(familyFiles, familyRegs)
	refreshOSFontCache()
	sort.Strings(res.Families)
	return res, nil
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
	familyFiles := make(map[string][]string)
	familyRegs := make(map[string][]string)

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
		regName := importedRegistryName(family, safeName)
		registerUserFontOS(regName, fullPath)
		res.InstalledFiles = append(res.InstalledFiles, fullPath)
		familyFiles[family] = append(familyFiles[family], fullPath)
		familyRegs[family] = append(familyRegs[family], regName)
		if _, ok := seenFamily[family]; !ok {
			seenFamily[family] = struct{}{}
			res.Families = append(res.Families, family)
		}
	}

	if len(res.InstalledFiles) == 0 {
		return res, errors.New("no valid OpenType/TrueType font binaries found")
	}

	res.RecordIDs = m.recordImportedFonts(familyFiles, familyRegs)
	refreshOSFontCache()
	sort.Strings(res.Families)
	return res, nil
}

// zipContainsFonts reads only the central directory of a zip file (fast, O(entries), no extraction)
// to verify it actually contains at least one .ttf or .otf font file.
func zipContainsFonts(zipPath string) bool {
	rc, err := zip.OpenReader(zipPath)
	if err != nil {
		return false
	}
	defer rc.Close()
	for _, f := range rc.File {
		if _, _, ok := isValidZipFontEntry(f); ok {
			return true
		}
	}
	return false
}

// RecentDownloadedFonts lists .ttf/.otf files and .zip archives that genuinely contain
// fonts, modified within maxAge inside the user's Downloads directory.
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
		fullPath := filepath.Join(downloadsDir, entry.Name())
		if ext == ".zip" && !zipContainsFonts(fullPath) {
			continue
		}
		out = append(out, RecentDownloadItem{
			Name:       entry.Name(),
			Path:       fullPath,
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
