// SPDX-License-Identifier: MIT
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const MaxWriteBytes = 512 << 20 // 512 MB max per saved document

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

var allowedWriteExts = map[string]bool{
	".photoia": true,
	".psd":     true,
	".psb":     true,
	".png":     true,
	".jpg":     true,
	".jpeg":    true,
	".webp":    true,
	".avif":    true,
	".tiff":    true,
	".tif":     true,
	".gif":     true,
	".svg":     true,
	".pdf":     true,
	".json":    true,
}

type Root struct {
	RootID string `json:"rootId"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

type FileEntry struct {
	RootID       string `json:"rootId"`
	RelPath      string `json:"relPath"`
	Name         string `json:"name"`
	SizeBytes    int64  `json:"sizeBytes"`
	ModifiedAt   string `json:"modifiedAt"`
	VersionCount int    `json:"versionCount"`
}

// VersionRecord represents one immutable snapshot of a saved workspace file.
// Versions are content-addressed by SHA-256 and retained without a hard cap
// to support unlimited rollback.
type VersionRecord struct {
	VersionID string `json:"versionId"`
	RelPath   string `json:"relPath"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
	Kind      string `json:"kind"` // manual, autosave, restore
	Label     string `json:"label,omitempty"`
	SavedAt   string `json:"savedAt"`
}

type historyIndex struct {
	Files map[string][]VersionRecord `json:"files"`
}

type Manager struct {
	mu                sync.RWMutex
	historyMu         sync.Mutex
	historyIndexReads atomic.Int64
	configPath        string
	roots             []Root
}

type persistedWorkspaces struct {
	Dirs []string `json:"workspaceDirs"`
}

func defaultConfigPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "photodew-agent", "workspaces.json")
}

func NewManager(configPath string) *Manager {
	if configPath == "" {
		configPath = defaultConfigPath()
	}
	m := &Manager{
		configPath: configPath,
	}
	for _, d := range loadPersisted(configPath) {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			m.roots = append(m.roots, makeRoot(d))
		}
	}
	return m
}

func makeRoot(cleanPath string) Root {
	sum := sha256.Sum256([]byte(cleanPath))
	return Root{
		RootID: "ws_" + hex.EncodeToString(sum[:6]),
		Name:   filepath.Base(cleanPath),
		Path:   cleanPath,
	}
}

func cleanDirPath(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "~/") || trimmed == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trimmed == "~" {
				trimmed = home
			} else {
				trimmed = filepath.Join(home, trimmed[2:])
			}
		}
	}
	return filepath.Clean(trimmed)
}

func loadPersisted(cfgPath string) []string {
	if cfgPath == "" {
		return nil
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil
	}
	var cfg persistedWorkspaces
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	out := make([]string, 0, len(cfg.Dirs))
	seen := make(map[string]struct{})
	for _, d := range cfg.Dirs {
		d = cleanDirPath(d)
		if d != "" {
			if _, ok := seen[d]; !ok {
				seen[d] = struct{}{}
				out = append(out, d)
			}
		}
	}
	return out
}

func (m *Manager) saveLocked() {
	if m.configPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.configPath), 0o755); err != nil {
		return
	}
	dirs := make([]string, 0, len(m.roots))
	for _, r := range m.roots {
		dirs = append(dirs, r.Path)
	}
	data, err := json.MarshalIndent(persistedWorkspaces{Dirs: dirs}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(m.configPath, data, 0o600)
}

func (m *Manager) Roots() []Root {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Root, len(m.roots))
	copy(out, m.roots)
	return out
}

func (m *Manager) AddRoot(dir string) (Root, error) {
	cleaned := cleanDirPath(dir)
	if cleaned == "" {
		return Root{}, errors.New("workspace directory path is empty")
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return Root{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return Root{}, err
	}
	if !info.IsDir() {
		return Root{}, errors.New("path is not a directory")
	}

	root := makeRoot(resolved)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.roots {
		if existing.Path == root.Path {
			return existing, nil
		}
	}
	m.roots = append(m.roots, root)
	m.saveLocked()
	return root, nil
}

func (m *Manager) RemoveRoot(rootIDOrPath string) {
	target := strings.TrimSpace(rootIDOrPath)
	cleaned := cleanDirPath(target)
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make([]Root, 0, len(m.roots))
	for _, r := range m.roots {
		if r.RootID != target && r.Path != cleaned {
			next = append(next, r)
		}
	}
	m.roots = next
	m.saveLocked()
}

func (m *Manager) findRoot(rootID string) (Root, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.roots {
		if r.RootID == rootID {
			return r, true
		}
	}
	return Root{}, false
}

// resolveSafePath strictly confines relPath inside the authorized workspace root
// and prevents path traversal (..) or symlink escapes.
func (m *Manager) resolveSafePath(rootID, relPath string) (string, string, error) {
	root, ok := m.findRoot(rootID)
	if !ok {
		return "", "", errors.New("workspace root not authorized")
	}
	rel := strings.TrimSpace(relPath)
	if rel == "" || filepath.IsAbs(rel) {
		return "", "", errors.New("invalid relative file path")
	}
	cleanRel := filepath.Clean(filepath.FromSlash(rel))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", "", errors.New("path traversal rejected")
	}

	realRoot, err := filepath.EvalSymlinks(root.Path)
	if err != nil {
		return "", "", fmt.Errorf("workspace root unavailable: %w", err)
	}
	candidate := filepath.Join(realRoot, cleanRel)

	// Verify every existing ancestor does not escape via symlink.
	checkPath := filepath.Dir(candidate)
	for {
		if realCheck, statErr := filepath.EvalSymlinks(checkPath); statErr == nil {
			relCheck, relErr := filepath.Rel(realRoot, realCheck)
			if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
				return "", "", errors.New("symlink escape rejected")
			}
			break
		}
		parent := filepath.Dir(checkPath)
		if parent == checkPath {
			break
		}
		checkPath = parent
	}

	// If target file already exists and is a symlink, verify its destination too.
	if linfo, err := os.Lstat(candidate); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		realTarget, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "", "", errors.New("invalid symlink target")
		}
		relCheck, relErr := filepath.Rel(realRoot, realTarget)
		if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
			return "", "", errors.New("symlink escape rejected")
		}
	}

	return candidate, filepath.ToSlash(cleanRel), nil
}

func (m *Manager) ListFiles(rootID string) ([]FileEntry, error) {
	root, ok := m.findRoot(rootID)
	if !ok {
		return nil, errors.New("workspace root not authorized")
	}
	out := make([]FileEntry, 0, 32)
	const maxEntries = 500
	err := filepath.WalkDir(root.Path, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && p != root.Path {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= maxEntries {
			return filepath.SkipAll
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !allowedWriteExts[ext] {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root.Path, p)
		if relErr != nil {
			return nil
		}
		out = append(out, FileEntry{
			RootID:     root.RootID,
			RelPath:    filepath.ToSlash(rel),
			Name:       d.Name(),
			SizeBytes:  info.Size(),
			ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModifiedAt > out[j].ModifiedAt
	})
	return out, nil
}

func (m *Manager) ReadFile(rootID, relPath string) ([]byte, FileEntry, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()

	fullPath, cleanRel, err := m.resolveSafePath(rootID, relPath)
	if err != nil {
		return nil, FileEntry{}, err
	}
	ext := strings.ToLower(filepath.Ext(fullPath))
	if !allowedWriteExts[ext] {
		return nil, FileEntry{}, errors.New("file extension not allowed in workspace")
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return nil, FileEntry{}, err
	}
	if info.IsDir() {
		return nil, FileEntry{}, errors.New("path is a directory")
	}
	if info.Size() > MaxWriteBytes {
		return nil, FileEntry{}, errors.New("file exceeds 512 MB limit")
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, FileEntry{}, err
	}
	return data, FileEntry{
		RootID:     rootID,
		RelPath:    cleanRel,
		Name:       filepath.Base(fullPath),
		SizeBytes:  info.Size(),
		ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
	}, nil
}

func (m *Manager) historyDir(rootPath string) string {
	return filepath.Join(rootPath, ".photodew-history")
}

func (m *Manager) loadHistoryLocked(rootPath string) historyIndex {
	m.historyIndexReads.Add(1)
	idxPath := filepath.Join(m.historyDir(rootPath), "index.json")
	data, err := os.ReadFile(idxPath)
	if err != nil {
		return historyIndex{Files: make(map[string][]VersionRecord)}
	}
	var idx historyIndex
	if err := json.Unmarshal(data, &idx); err != nil || idx.Files == nil {
		return historyIndex{Files: make(map[string][]VersionRecord)}
	}
	return idx
}

// HistoryIndexReadCount returns the total number of times .photodew-history/index.json
// has been loaded by this Manager (useful for verifying single-read efficiency).
func (m *Manager) HistoryIndexReadCount() int64 {
	return m.historyIndexReads.Load()
}

// VersionCounts loads .photodew-history/index.json once for the given workspace
// directory (or authorized rootID) and returns a map of relPath -> version count.
func (m *Manager) VersionCounts(dir string) map[string]int {
	targetDir := strings.TrimSpace(dir)
	if root, ok := m.findRoot(targetDir); ok {
		targetDir = root.Path
	}
	if targetDir == "" {
		return map[string]int{}
	}
	m.historyMu.Lock()
	idx := m.loadHistoryLocked(targetDir)
	m.historyMu.Unlock()
	counts := make(map[string]int, len(idx.Files))
	for relPath, versions := range idx.Files {
		counts[relPath] = len(versions)
	}
	return counts
}

func (m *Manager) saveHistoryLocked(rootPath string, idx historyIndex) error {
	hDir := m.historyDir(rootPath)
	if err := os.MkdirAll(hDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(hDir, ".index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, filepath.Join(hDir, "index.json"))
}

func (m *Manager) recordSnapshotLocked(rootPath, cleanRel string, data []byte, kind, label string) (VersionRecord, error) {
	if kind == "" {
		kind = "manual"
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	objDir := filepath.Join(m.historyDir(rootPath), "objects")
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		return VersionRecord{}, err
	}
	objPath := filepath.Join(objDir, shaHex)
	if _, err := os.Stat(objPath); os.IsNotExist(err) {
		tmp, err := os.CreateTemp(objDir, ".obj-*.tmp")
		if err != nil {
			return VersionRecord{}, err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return VersionRecord{}, err
		}
		_ = tmp.Close()
		if err := os.Rename(tmpPath, objPath); err != nil {
			_ = os.Remove(tmpPath)
			return VersionRecord{}, err
		}
	}

	idx := m.loadHistoryLocked(rootPath)
	existing := idx.Files[cleanRel]
	// Deduplicate consecutive identical autosaves so rapid saves never bloat history.
	if len(existing) > 0 && existing[0].SHA256 == shaHex && kind == "autosave" {
		return existing[0], nil
	}

	rec := VersionRecord{
		VersionID: fmt.Sprintf("v_%d_%s", time.Now().UTC().UnixNano(), shaHex[:8]),
		RelPath:   cleanRel,
		SHA256:    shaHex,
		SizeBytes: int64(len(data)),
		Kind:      kind,
		Label:     strings.TrimSpace(label),
		SavedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	// Prepend newest first; never truncate -> unlimited rollback history.
	idx.Files[cleanRel] = append([]VersionRecord{rec}, existing...)
	if err := m.saveHistoryLocked(rootPath, idx); err != nil {
		return VersionRecord{}, err
	}
	return rec, nil
}

// WriteFile atomically writes an image/document file inside an authorized workspace root
// and automatically records a deduplicated version snapshot.
func (m *Manager) WriteFile(rootID, relPath string, data []byte) (FileEntry, error) {
	entry, _, err := m.WriteFileVersioned(rootID, relPath, data, "manual", "")
	return entry, err
}

// WriteFileVersioned performs an atomic write and records an immutable version snapshot
// (kind: "manual" | "autosave" | "restore") for unlimited rollback.
func (m *Manager) WriteFileVersioned(rootID, relPath string, data []byte, kind, label string) (FileEntry, VersionRecord, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	return m.writeFileVersionedLocked(rootID, relPath, data, kind, label)
}

func (m *Manager) writeFileVersionedLocked(rootID, relPath string, data []byte, kind, label string) (FileEntry, VersionRecord, error) {
	if len(data) > MaxWriteBytes {
		return FileEntry{}, VersionRecord{}, errors.New("file exceeds 512 MB limit")
	}
	fullPath, cleanRel, err := m.resolveSafePath(rootID, relPath)
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	root, ok := m.findRoot(rootID)
	if !ok {
		return FileEntry{}, VersionRecord{}, errors.New("workspace root not authorized")
	}
	ext := strings.ToLower(filepath.Ext(fullPath))
	if !allowedWriteExts[ext] {
		return FileEntry{}, VersionRecord{}, fmt.Errorf("file extension %q is not allowed for direct save", ext)
	}
	parentDir := filepath.Dir(fullPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return FileEntry{}, VersionRecord{}, err
	}

	// If a file already existed on disk before version tracking started, capture it first.
	idx := m.loadHistoryLocked(root.Path)
	if len(idx.Files[cleanRel]) == 0 {
		if prevData, prevErr := os.ReadFile(fullPath); prevErr == nil && len(prevData) > 0 {
			_, _ = m.recordSnapshotLocked(root.Path, cleanRel, prevData, "autosave", "Before first PhotoDew save")
		}
	}

	tmp, err := os.CreateTemp(parentDir, ".photodew-save-*.tmp")
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return FileEntry{}, VersionRecord{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return FileEntry{}, VersionRecord{}, err
	}
	if err := tmp.Close(); err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	if err := os.Rename(tmpPath, fullPath); err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	cleanup = false

	ver, err := m.recordSnapshotLocked(root.Path, cleanRel, data, kind, label)
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		return FileEntry{}, ver, err
	}
	idxAfter := m.loadHistoryLocked(root.Path)
	return FileEntry{
		RootID:       rootID,
		RelPath:      cleanRel,
		Name:         filepath.Base(fullPath),
		SizeBytes:    info.Size(),
		ModifiedAt:   info.ModTime().UTC().Format(time.RFC3339),
		VersionCount: len(idxAfter.Files[cleanRel]),
	}, ver, nil
}

// ListVersions returns all immutable snapshots for a file (newest first, unlimited depth).
func (m *Manager) ListVersions(rootID, relPath string) ([]VersionRecord, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()

	_, cleanRel, err := m.resolveSafePath(rootID, relPath)
	if err != nil {
		return nil, err
	}
	root, ok := m.findRoot(rootID)
	if !ok {
		return nil, errors.New("workspace root not authorized")
	}
	idx := m.loadHistoryLocked(root.Path)
	list := idx.Files[cleanRel]
	out := make([]VersionRecord, len(list))
	copy(out, list)
	return out, nil
}

// RestoreVersion rolls back a workspace file to any previous versionId atomically.
// The current state is preserved in history so rollbacks are always reversible.
func (m *Manager) RestoreVersion(rootID, relPath, versionID string) (FileEntry, VersionRecord, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()

	_, cleanRel, err := m.resolveSafePath(rootID, relPath)
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	root, ok := m.findRoot(rootID)
	if !ok {
		return FileEntry{}, VersionRecord{}, errors.New("workspace root not authorized")
	}
	idx := m.loadHistoryLocked(root.Path)
	var target *VersionRecord
	for i := range idx.Files[cleanRel] {
		if idx.Files[cleanRel][i].VersionID == versionID {
			target = &idx.Files[cleanRel][i]
			break
		}
	}
	if target == nil {
		return FileEntry{}, VersionRecord{}, fmt.Errorf("version %q not found", versionID)
	}
	if !sha256HexRe.MatchString(target.SHA256) {
		return FileEntry{}, VersionRecord{}, errors.New("invalid version object checksum")
	}
	objPath := filepath.Join(m.historyDir(root.Path), "objects", target.SHA256)
	data, err := os.ReadFile(objPath)
	if err != nil {
		return FileEntry{}, VersionRecord{}, fmt.Errorf("version object missing: %w", err)
	}
	return m.writeFileVersionedLocked(rootID, cleanRel, data, "restore", "Restored")
}
