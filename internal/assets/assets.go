// SPDX-License-Identifier: MIT
package assets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// AssetEntry describes a local creative asset (LUT, brush, gradient, pattern, image/logo)
// inside a user-authorized local asset folder.
type AssetEntry struct {
	AssetRef  string `json:"assetRef"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // lut, brush, gradient, pattern, image
	Ext       string `json:"ext"`
	SizeBytes int64  `json:"sizeBytes"`
	Folder    string `json:"folder"`
	path      string
}

type Registry struct {
	mu         sync.RWMutex
	dirs       []string
	configPath string
	items      []AssetEntry
	byRef      map[string]AssetEntry
}

type persistedAssets struct {
	AssetDirs []string `json:"assetDirs"`
}

func defaultConfigPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "photodew-agent", "assets.json")
}

func NewRegistry(configPath string) *Registry {
	if configPath == "" {
		configPath = defaultConfigPath()
	}
	r := &Registry{
		dirs:       loadDirs(configPath),
		configPath: configPath,
		byRef:      make(map[string]AssetEntry),
	}
	r.Refresh()
	return r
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

func loadDirs(cfgPath string) []string {
	if cfgPath == "" {
		return nil
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil
	}
	var cfg persistedAssets
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	out := make([]string, 0, len(cfg.AssetDirs))
	seen := make(map[string]struct{})
	for _, d := range cfg.AssetDirs {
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

func saveDirs(cfgPath string, dirs []string) {
	if cfgPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(persistedAssets{AssetDirs: dirs}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(cfgPath, data, 0o600)
}

func classifyExt(ext string) (string, bool) {
	switch strings.ToLower(ext) {
	case ".cube", ".3dl":
		return "lut", true
	case ".abr":
		return "brush", true
	case ".grd":
		return "gradient", true
	case ".pat":
		return "pattern", true
	case ".png", ".webp", ".svg", ".jpg", ".jpeg", ".psd":
		return "image", true
	default:
		return "", false
	}
}

func MimeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".cube", ".3dl":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func (r *Registry) Dirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.dirs))
	copy(out, r.dirs)
	return out
}

func (r *Registry) AddDir(dir string) (int, error) {
	cleaned := cleanDirPath(dir)
	if cleaned == "" {
		return 0, errors.New("directory path is empty")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, errors.New("path is not a directory")
	}
	r.mu.Lock()
	exists := false
	for _, d := range r.dirs {
		if d == cleaned {
			exists = true
			break
		}
	}
	if !exists {
		r.dirs = append(r.dirs, cleaned)
		saveDirs(r.configPath, r.dirs)
	}
	r.mu.Unlock()
	return r.Refresh(), nil
}

func (r *Registry) RemoveDir(dir string) int {
	cleaned := cleanDirPath(dir)
	r.mu.Lock()
	next := make([]string, 0, len(r.dirs))
	for _, d := range r.dirs {
		if d != cleaned {
			next = append(next, d)
		}
	}
	r.dirs = next
	saveDirs(r.configPath, r.dirs)
	r.mu.Unlock()
	return r.Refresh()
}

func (r *Registry) List(kindFilter string) []AssetEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	kindFilter = strings.ToLower(strings.TrimSpace(kindFilter))
	if kindFilter == "" || kindFilter == "all" {
		out := make([]AssetEntry, len(r.items))
		copy(out, r.items)
		return out
	}
	out := make([]AssetEntry, 0, len(r.items))
	for _, it := range r.items {
		if it.Kind == kindFilter {
			out = append(out, it)
		}
	}
	return out
}

func (r *Registry) ReadAsset(ref string) ([]byte, AssetEntry, bool) {
	r.mu.RLock()
	entry, ok := r.byRef[ref]
	r.mu.RUnlock()
	if !ok || entry.path == "" {
		return nil, AssetEntry{}, false
	}
	data, err := os.ReadFile(entry.path)
	if err != nil {
		return nil, AssetEntry{}, false
	}
	return data, entry, true
}

func (r *Registry) Refresh() int {
	dirs := r.Dirs()
	byRef := make(map[string]AssetEntry)
	const maxAssets = 2000

	for _, root := range dirs {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		folderLabel := filepath.Base(root)
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if len(byRef) >= maxAssets {
				return filepath.SkipAll
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			kind, ok := classifyExt(ext)
			if !ok {
				return nil
			}
			finfo, statErr := d.Info()
			if statErr != nil || finfo.Size() == 0 || finfo.Size() > 128*1024*1024 {
				return nil
			}
			sum := sha256.Sum256([]byte(p))
			ref := "ast_" + hex.EncodeToString(sum[:8])
			byRef[ref] = AssetEntry{
				AssetRef:  ref,
				Name:      d.Name(),
				Kind:      kind,
				Ext:       strings.TrimPrefix(ext, "."),
				SizeBytes: finfo.Size(),
				Folder:    folderLabel,
				path:      p,
			}
			return nil
		})
	}

	list := make([]AssetEntry, 0, len(byRef))
	for _, it := range byRef {
		list = append(list, it)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind < list[j].Kind
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})

	r.mu.Lock()
	r.items = list
	r.byRef = byRef
	r.mu.Unlock()
	return len(list)
}
