// SPDX-License-Identifier: MIT
package fonts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"golang.org/x/image/font/sfnt"
)

// FontEntry describes a locally installed OS font exposed to PhotoDew.
// Filesystem paths are never exposed to web clients; clients reference fonts only by FontRef.
type FontEntry struct {
	FontRef        string  `json:"fontRef"`
	Family         string  `json:"family"`
	Style          string  `json:"style"`
	PostscriptName *string `json:"postscriptName"`
	Previewable    bool    `json:"previewable"`
	Embeddable     *bool   `json:"embeddable"`
	Format         string  `json:"format"`
	path           string
}

type Registry struct {
	mu          sync.RWMutex
	defaultDirs []string
	customDirs  []string
	configPath  string
	fonts       []FontEntry
	byRef       map[string]FontEntry
}

type persistedConfig struct {
	CustomFontDirs []string `json:"customFontDirs"`
}

func defaultConfigPath() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "photodew-agent", "config.json")
}

func DefaultFontDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		dirs := []string{
			"/System/Library/Fonts",
			"/Library/Fonts",
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Library", "Fonts"))
		}
		return dirs
	case "windows":
		dirs := []string{}
		if winDir := os.Getenv("WINDIR"); winDir != "" {
			dirs = append(dirs, filepath.Join(winDir, "Fonts"))
		} else {
			dirs = append(dirs, `C:\Windows\Fonts`)
		}
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			dirs = append(dirs, filepath.Join(localApp, "Microsoft", "Windows", "Fonts"))
		}
		return dirs
	default: // linux & bsd
		dirs := []string{
			"/usr/share/fonts",
			"/usr/local/share/fonts",
		}
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, ".local", "share", "fonts"),
				filepath.Join(home, ".fonts"),
			)
		}
		return dirs
	}
}

func NewRegistry(extraDirs ...string) *Registry {
	cfgPath := defaultConfigPath()
	custom := loadPersistedDirs(cfgPath)
	for _, d := range extraDirs {
		d = cleanDirPath(d)
		if d != "" && !containsString(custom, d) {
			custom = append(custom, d)
		}
	}
	r := &Registry{
		defaultDirs: DefaultFontDirs(),
		customDirs:  custom,
		configPath:  cfgPath,
		byRef:       make(map[string]FontEntry),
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

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func loadPersistedDirs(cfgPath string) []string {
	if cfgPath == "" {
		return nil
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil
	}
	var cfg persistedConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	out := make([]string, 0, len(cfg.CustomFontDirs))
	for _, d := range cfg.CustomFontDirs {
		d = cleanDirPath(d)
		if d != "" && !containsString(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func savePersistedDirs(cfgPath string, dirs []string) {
	if cfgPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(persistedConfig{CustomFontDirs: dirs}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(cfgPath, data, 0o600)
}

func (r *Registry) Dirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.defaultDirs)+len(r.customDirs))
	out = append(out, r.defaultDirs...)
	out = append(out, r.customDirs...)
	return out
}

func (r *Registry) CustomDirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.customDirs))
	copy(out, r.customDirs)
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
	if !containsString(r.customDirs, cleaned) && !containsString(r.defaultDirs, cleaned) {
		r.customDirs = append(r.customDirs, cleaned)
		savePersistedDirs(r.configPath, r.customDirs)
	}
	r.mu.Unlock()
	return r.Refresh(), nil
}

func (r *Registry) RemoveDir(dir string) int {
	cleaned := cleanDirPath(dir)
	r.mu.Lock()
	next := make([]string, 0, len(r.customDirs))
	for _, existing := range r.customDirs {
		if existing != cleaned {
			next = append(next, existing)
		}
	}
	r.customDirs = next
	savePersistedDirs(r.configPath, r.customDirs)
	r.mu.Unlock()
	return r.Refresh()
}

func (r *Registry) List() []FontEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]FontEntry, len(r.fonts))
	copy(out, r.fonts)
	return out
}

func (r *Registry) ReadFontFile(fontRef string) ([]byte, FontEntry, bool) {
	r.mu.RLock()
	entry, ok := r.byRef[fontRef]
	r.mu.RUnlock()
	if !ok || entry.path == "" {
		return nil, FontEntry{}, false
	}
	data, err := os.ReadFile(entry.path)
	if err != nil {
		return nil, FontEntry{}, false
	}
	return data, entry, true
}

func (r *Registry) Refresh() int {
	dirs := r.Dirs()

	byRef := make(map[string]FontEntry)
	seenFamilyStyle := make(map[string]struct{})

	for _, root := range dirs {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if ext != ".ttf" && ext != ".otf" && ext != ".woff2" && ext != ".woff" {
				return nil
			}
			entry, ok := inspectFontFile(p, ext)
			if !ok {
				return nil
			}
			dedupKey := strings.ToLower(entry.Family + "|" + entry.Style)
			if _, exists := seenFamilyStyle[dedupKey]; exists {
				return nil
			}
			seenFamilyStyle[dedupKey] = struct{}{}
			byRef[entry.FontRef] = entry
			return nil
		})
	}

	list := make([]FontEntry, 0, len(byRef))
	for _, entry := range byRef {
		list = append(list, entry)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Family == list[j].Family {
			return list[i].Style < list[j].Style
		}
		return strings.ToLower(list[i].Family) < strings.ToLower(list[j].Family)
	})

	r.mu.Lock()
	r.fonts = list
	r.byRef = byRef
	r.mu.Unlock()
	return len(list)
}

func inspectFontFile(path, ext string) (FontEntry, bool) {
	fileName := filepath.Base(path)
	if fileName == "" || strings.HasPrefix(fileName, ".") {
		return FontEntry{}, false
	}

	sum := sha256.Sum256([]byte(path))
	ref := "f_" + hex.EncodeToString(sum[:8])
	format := strings.TrimPrefix(ext, ".")

	// Fallback metadata from filename.
	base := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	family := strings.ReplaceAll(base, "_", " ")
	style := "Regular"
	var psName *string

	if ext == ".ttf" || ext == ".otf" {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 && len(data) <= 32*1024*1024 {
			if parsed, err := sfnt.Parse(data); err == nil {
				var buf sfnt.Buffer
				if name, err := parsed.Name(&buf, sfnt.NameIDTypographicFamily); err == nil && strings.TrimSpace(name) != "" {
					family = strings.TrimSpace(name)
				} else if name, err := parsed.Name(&buf, sfnt.NameIDFamily); err == nil && strings.TrimSpace(name) != "" {
					family = strings.TrimSpace(name)
				}
				if sub, err := parsed.Name(&buf, sfnt.NameIDTypographicSubfamily); err == nil && strings.TrimSpace(sub) != "" {
					style = strings.TrimSpace(sub)
				} else if sub, err := parsed.Name(&buf, sfnt.NameIDSubfamily); err == nil && strings.TrimSpace(sub) != "" {
					style = strings.TrimSpace(sub)
				}
				if ps, err := parsed.Name(&buf, sfnt.NameIDPostScript); err == nil && strings.TrimSpace(ps) != "" {
					v := strings.TrimSpace(ps)
					psName = &v
				}
			}
		}
	}

	if family == "" || strings.HasPrefix(family, ".") {
		return FontEntry{}, false
	}
	embeddable := true
	return FontEntry{
		FontRef:        ref,
		Family:         family,
		Style:          style,
		PostscriptName: psName,
		Previewable:    true,
		Embeddable:     &embeddable,
		Format:         format,
		path:           path,
	}, true
}

func MimeForFormat(format string) string {
	switch strings.ToLower(format) {
	case "otf":
		return "font/otf"
	case "woff2":
		return "font/woff2"
	case "woff":
		return "font/woff"
	default:
		return "font/ttf"
	}
}
