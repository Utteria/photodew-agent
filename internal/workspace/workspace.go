// SPDX-License-Identifier: MIT
package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxWriteBytes             = 512 << 20 // 512 MiB max per saved document
	DefaultMaxVersionsPerFile = 30        // Default max retained versions per file
	DefaultMaxHistoryBytes    = 2 << 30   // 2 GiB default max history object storage per workspace
)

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
// Versions are content-addressed by SHA-256 and pruned according to per-file
// and per-workspace history quotas.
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
	mu                 sync.RWMutex
	historyMu          sync.Mutex
	historyIndexReads  atomic.Int64
	versionSeq         atomic.Uint64
	configPath         string
	roots              []Root
	maxVersionsPerFile int
	maxHistoryBytes    int64
	// beforeTargetRename is an internal test hook invoked after the history snapshot
	// and index have been synced to disk, immediately before os.Rename over the target.
	beforeTargetRename func(targetPath, objPath string) error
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
		configPath:         configPath,
		maxVersionsPerFile: DefaultMaxVersionsPerFile,
		maxHistoryBytes:    DefaultMaxHistoryBytes,
	}
	for _, d := range loadPersisted(configPath) {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			m.roots = append(m.roots, makeRoot(d))
		}
	}
	return m
}

// SetHistoryLimits configures per-file version count and per-workspace total
// history object byte caps (primarily for deterministic unit testing).
// Non-positive values fall back to production defaults.
func (m *Manager) SetHistoryLimits(maxVersionsPerFile int, maxHistoryBytes int64) {
	if maxVersionsPerFile <= 0 {
		maxVersionsPerFile = DefaultMaxVersionsPerFile
	}
	if maxHistoryBytes <= 0 {
		maxHistoryBytes = DefaultMaxHistoryBytes
	}
	m.historyMu.Lock()
	m.maxVersionsPerFile = maxVersionsPerFile
	m.maxHistoryBytes = maxHistoryBytes
	m.historyMu.Unlock()
}

func (m *Manager) historyLimitsLocked() (int, int64) {
	maxVer := m.maxVersionsPerFile
	if maxVer <= 0 {
		maxVer = DefaultMaxVersionsPerFile
	}
	maxBytes := m.maxHistoryBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxHistoryBytes
	}
	return maxVer, maxBytes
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

func openRegularNoSymlink(path string, maxBytes int64) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("symlinks are not allowed")
	}
	if linfo.IsDir() {
		return nil, nil, errors.New("path is a directory")
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, errors.New("path is not a regular file")
	}
	if maxBytes > 0 && linfo.Size() > maxBytes {
		return nil, nil, errors.New("file exceeds 512 MB limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if finfo.IsDir() || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errors.New("file changed or is not a regular file")
	}
	if maxBytes > 0 && finfo.Size() > maxBytes {
		_ = f.Close()
		return nil, nil, errors.New("file exceeds 512 MB limit")
	}
	return f, finfo, nil
}

// OpenFile opens an authorized workspace file for streaming reads after verifying
// via Lstat and open fd Stat that it is a regular non-symlink file within MaxWriteBytes,
// and populates FileEntry.VersionCount with a single index.json read.
func (m *Manager) OpenFile(rootID, relPath string) (*os.File, os.FileInfo, FileEntry, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()

	fullPath, cleanRel, err := m.resolveSafePath(rootID, relPath)
	if err != nil {
		return nil, nil, FileEntry{}, err
	}
	root, ok := m.findRoot(rootID)
	if !ok {
		return nil, nil, FileEntry{}, errors.New("workspace root not authorized")
	}
	ext := strings.ToLower(filepath.Ext(fullPath))
	if !allowedWriteExts[ext] {
		return nil, nil, FileEntry{}, errors.New("file extension not allowed in workspace")
	}
	f, finfo, err := openRegularNoSymlink(fullPath, MaxWriteBytes)
	if err != nil {
		return nil, nil, FileEntry{}, err
	}
	idx := m.loadHistoryLocked(root.Path)
	entry := FileEntry{
		RootID:       rootID,
		RelPath:      cleanRel,
		Name:         filepath.Base(fullPath),
		SizeBytes:    finfo.Size(),
		ModifiedAt:   finfo.ModTime().UTC().Format(time.RFC3339),
		VersionCount: len(idx.Files[cleanRel]),
	}
	return f, finfo, entry, nil
}

func (m *Manager) ReadFile(rootID, relPath string) ([]byte, FileEntry, error) {
	f, _, entry, err := m.OpenFile(rootID, relPath)
	if err != nil {
		return nil, FileEntry{}, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxWriteBytes+1))
	if err != nil {
		return nil, FileEntry{}, err
	}
	if int64(len(data)) > MaxWriteBytes {
		return nil, FileEntry{}, errors.New("file exceeds 512 MB limit")
	}
	return data, entry, nil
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

func cloneHistoryIndex(idx historyIndex) historyIndex {
	cp := historyIndex{Files: make(map[string][]VersionRecord, len(idx.Files))}
	for k, v := range idx.Files {
		vc := make([]VersionRecord, len(v))
		copy(vc, v)
		cp.Files[k] = vc
	}
	return cp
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

func writeStreamToTempFile(dir, prefix string, r io.Reader, maxBytes int64) (string, string, int64, error) {
	tmp, err := os.CreateTemp(dir, prefix)
	if err != nil {
		return "", "", 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	written, err := io.CopyBuffer(io.MultiWriter(tmp, hasher), io.LimitReader(r, maxBytes+1), buf)
	if err != nil {
		_ = tmp.Close()
		return "", "", 0, err
	}
	if written > maxBytes {
		_ = tmp.Close()
		return "", "", 0, errors.New("file exceeds 512 MB limit")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, err
	}
	cleanup = false
	return tmpPath, hex.EncodeToString(hasher.Sum(nil)), written, nil
}

func (m *Manager) ensureHistoryObjectFromFileLocked(rootPath, srcPath, shaHex string) (string, error) {
	objDir := filepath.Join(m.historyDir(rootPath), "objects")
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		return "", err
	}
	objPath := filepath.Join(objDir, shaHex)
	if st, err := os.Lstat(objPath); err == nil && st.Mode().IsRegular() {
		return objPath, nil
	}

	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	tmp, err := os.CreateTemp(objDir, ".obj-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, 64*1024)
	if _, err := io.CopyBuffer(tmp, src, buf); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, objPath); err != nil {
		return "", err
	}
	cleanup = false
	return objPath, nil
}

func (m *Manager) nextVersionID(shaHex string) string {
	seq := m.versionSeq.Add(1)
	return fmt.Sprintf("v_%020d_%06d_%s", time.Now().UTC().UnixNano(), seq, shaHex[:8])
}

func (m *Manager) capturePreExistingFileLocked(rootPath, fullPath, cleanRel string, idx *historyIndex) error {
	if len(idx.Files[cleanRel]) > 0 {
		return nil
	}
	f, finfo, err := openRegularNoSymlink(fullPath, MaxWriteBytes)
	if err != nil {
		return nil
	}
	if finfo.Size() == 0 {
		_ = f.Close()
		return nil
	}
	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	n, copyErr := io.CopyBuffer(hasher, io.LimitReader(f, MaxWriteBytes+1), buf)
	_ = f.Close()
	if copyErr != nil || n == 0 || n > MaxWriteBytes {
		return nil
	}
	shaHex := hex.EncodeToString(hasher.Sum(nil))
	if _, err := m.ensureHistoryObjectFromFileLocked(rootPath, fullPath, shaHex); err != nil {
		return err
	}
	rec := VersionRecord{
		VersionID: m.nextVersionID(shaHex),
		RelPath:   cleanRel,
		SHA256:    shaHex,
		SizeBytes: n,
		Kind:      "autosave",
		Label:     "Before first PhotoDew save",
		SavedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	idx.Files[cleanRel] = append([]VersionRecord{rec}, idx.Files[cleanRel]...)
	return nil
}

func isOlderVersion(a, b VersionRecord) bool {
	if a.SavedAt != b.SavedAt {
		return a.SavedAt < b.SavedAt
	}
	return a.VersionID < b.VersionID
}

func (m *Manager) pruneHistoryLocked(rootPath string, idx *historyIndex, protectedRel string) bool {
	maxVer, maxBytes := m.historyLimitsLocked()
	pruned := false

	// 1. Enforce max versions per file (newest first).
	for rel, versions := range idx.Files {
		if len(versions) > maxVer {
			idx.Files[rel] = versions[:maxVer]
			pruned = true
		}
		if len(idx.Files[rel]) == 0 {
			delete(idx.Files, rel)
			pruned = true
		}
	}

	// 2. Compute unique referenced blob sizes and reference counts.
	objDir := filepath.Join(m.historyDir(rootPath), "objects")
	refCount := make(map[string]int)
	blobSize := make(map[string]int64)
	var totalBytes int64

	for _, versions := range idx.Files {
		for _, v := range versions {
			refCount[v.SHA256]++
			if _, seen := blobSize[v.SHA256]; !seen {
				sz := v.SizeBytes
				if st, err := os.Lstat(filepath.Join(objDir, v.SHA256)); err == nil && st.Mode().IsRegular() {
					sz = st.Size()
				}
				if sz < 0 {
					sz = 0
				}
				blobSize[v.SHA256] = sz
				totalBytes += sz
			}
		}
	}

	// 3. Enforce per-workspace total history object byte budget by evicting the
	// globally oldest version entries first (never deleting the newly saved version
	// if it is the sole remaining entry for protectedRel).
	for totalBytes > maxBytes {
		var victimRel string
		var victimRec VersionRecord
		found := false

		for rel, versions := range idx.Files {
			if len(versions) == 0 {
				continue
			}
			if rel == protectedRel && len(versions) == 1 {
				continue
			}
			oldest := versions[len(versions)-1]
			if !found || isOlderVersion(oldest, victimRec) {
				found = true
				victimRel = rel
				victimRec = oldest
			}
		}
		if !found {
			break
		}

		versions := idx.Files[victimRel]
		versions = versions[:len(versions)-1]
		if len(versions) == 0 {
			delete(idx.Files, victimRel)
		} else {
			idx.Files[victimRel] = versions
		}
		pruned = true

		sha := victimRec.SHA256
		if refCount[sha] > 0 {
			refCount[sha]--
			if refCount[sha] == 0 {
				totalBytes -= blobSize[sha]
				if totalBytes < 0 {
					totalBytes = 0
				}
			}
		}
	}
	return pruned
}

func (m *Manager) gcUnreferencedObjectsLocked(rootPath string, idx historyIndex) {
	referenced := make(map[string]struct{})
	for _, versions := range idx.Files {
		for _, v := range versions {
			referenced[v.SHA256] = struct{}{}
		}
	}
	objDir := filepath.Join(m.historyDir(rootPath), "objects")
	entries, err := os.ReadDir(objDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if !sha256HexRe.MatchString(name) {
			continue
		}
		if _, keep := referenced[name]; !keep {
			_ = os.Remove(filepath.Join(objDir, name))
		}
	}
}

// WriteFile atomically writes an image/document file inside an authorized workspace root
// and automatically records a deduplicated version snapshot.
func (m *Manager) WriteFile(rootID, relPath string, data []byte) (FileEntry, error) {
	entry, _, err := m.WriteFileVersioned(rootID, relPath, data, "manual", "")
	return entry, err
}

// WriteFileVersioned performs an atomic write and records an immutable version snapshot
// (kind: "manual" | "autosave" | "restore") synced to disk BEFORE replacing the target file.
func (m *Manager) WriteFileVersioned(rootID, relPath string, data []byte, kind, label string) (FileEntry, VersionRecord, error) {
	if int64(len(data)) > MaxWriteBytes {
		return FileEntry{}, VersionRecord{}, errors.New("file exceeds 512 MB limit")
	}
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	return m.writeFileVersionedStreamLocked(rootID, relPath, bytes.NewReader(data), kind, label)
}

// WriteFileVersionedStream streams r into a bounded temp file with inline SHA-256,
// durably writes and Sync()s the history snapshot object and index BEFORE atomically
// renaming the staged file over the workspace target, and prunes unreferenced blobs.
func (m *Manager) WriteFileVersionedStream(rootID, relPath string, r io.Reader, kind, label string) (FileEntry, VersionRecord, error) {
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	return m.writeFileVersionedStreamLocked(rootID, relPath, r, kind, label)
}

func (m *Manager) writeFileVersionedStreamLocked(rootID, relPath string, r io.Reader, kind, label string) (FileEntry, VersionRecord, error) {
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
	if st, err := os.Lstat(fullPath); err == nil && st.IsDir() {
		return FileEntry{}, VersionRecord{}, errors.New("target path is a directory")
	}
	parentDir := filepath.Dir(fullPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return FileEntry{}, VersionRecord{}, err
	}

	// 1. Stream payload into a bounded temp file in the target directory with inline SHA-256 + Sync().
	tmpPath, shaHex, written, err := writeStreamToTempFile(parentDir, ".photodew-save-*.tmp", r, MaxWriteBytes)
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	// 2. Load history index & snapshot any pre-existing untracked target BEFORE overwriting target.
	idx := m.loadHistoryLocked(root.Path)
	prevIdx := cloneHistoryIndex(idx)
	if err := m.capturePreExistingFileLocked(root.Path, fullPath, cleanRel, &idx); err != nil {
		return FileEntry{}, VersionRecord{}, err
	}

	// 3. Write, Sync(), and commit the new history object blob BEFORE touching the target file.
	objPath, err := m.ensureHistoryObjectFromFileLocked(root.Path, tmpPath, shaHex)
	if err != nil {
		return FileEntry{}, VersionRecord{}, err
	}

	// 4. Update index.json (with autosave dedup & quota pruning) and Sync() BEFORE target rename.
	if kind == "" {
		kind = "manual"
	}
	existing := idx.Files[cleanRel]
	var rec VersionRecord
	indexModified := false
	if len(existing) > 0 && existing[0].SHA256 == shaHex && kind == "autosave" {
		rec = existing[0]
		if len(prevIdx.Files[cleanRel]) != len(existing) {
			indexModified = true
		}
	} else {
		rec = VersionRecord{
			VersionID: m.nextVersionID(shaHex),
			RelPath:   cleanRel,
			SHA256:    shaHex,
			SizeBytes: written,
			Kind:      kind,
			Label:     strings.TrimSpace(label),
			SavedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		idx.Files[cleanRel] = append([]VersionRecord{rec}, existing...)
		indexModified = true
	}
	pruned := m.pruneHistoryLocked(root.Path, &idx, cleanRel)
	if indexModified || pruned {
		if err := m.saveHistoryLocked(root.Path, idx); err != nil {
			return FileEntry{}, VersionRecord{}, err
		}
	}

	// 5. Optional test hook to verify snapshot + index exist before target rename.
	if m.beforeTargetRename != nil {
		if err := m.beforeTargetRename(fullPath, objPath); err != nil {
			_ = m.saveHistoryLocked(root.Path, prevIdx)
			return FileEntry{}, VersionRecord{}, err
		}
	}

	// 6. Atomically replace the workspace target file.
	if err := os.Rename(tmpPath, fullPath); err != nil {
		_ = m.saveHistoryLocked(root.Path, prevIdx)
		return FileEntry{}, VersionRecord{}, err
	}
	cleanupTmp = false

	// 7. Garbage-collect ONLY object blobs no longer referenced by any retained version.
	m.gcUnreferencedObjectsLocked(root.Path, idx)

	info, err := os.Stat(fullPath)
	if err != nil {
		return FileEntry{}, rec, err
	}
	return FileEntry{
		RootID:       rootID,
		RelPath:      cleanRel,
		Name:         filepath.Base(fullPath),
		SizeBytes:    info.Size(),
		ModifiedAt:   info.ModTime().UTC().Format(time.RFC3339),
		VersionCount: len(idx.Files[cleanRel]),
	}, rec, nil
}

// ListVersions returns all retained immutable snapshots for a file (newest first).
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

// RestoreVersion rolls back a workspace file to any retained versionId atomically.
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
	objFile, _, err := openRegularNoSymlink(objPath, MaxWriteBytes)
	if err != nil {
		return FileEntry{}, VersionRecord{}, fmt.Errorf("version object missing: %w", err)
	}
	defer objFile.Close()
	return m.writeFileVersionedStreamLocked(rootID, cleanRel, objFile, "restore", "Restored")
}
