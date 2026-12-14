// SPDX-License-Identifier: MIT
package fonts

import (
	"crypto/sha256"
	"encoding/hex"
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
	mu       sync.RWMutex
	dirs     []string
	fonts    []FontEntry
	byRef    map[string]FontEntry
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
	dirs := append(DefaultFontDirs(), extraDirs...)
	r := &Registry{
		dirs:  dirs,
		byRef: make(map[string]FontEntry),
	}
	r.Refresh()
	return r
}

func (r *Registry) Dirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.dirs))
	copy(out, r.dirs)
	return out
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
	r.mu.RLock()
	dirs := append([]string(nil), r.dirs...)
	r.mu.RUnlock()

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
	sum := sha256.Sum256([]byte(path))
	ref := "f_" + hex.EncodeToString(sum[:8])
	format := strings.TrimPrefix(ext, ".")

	// Fallback metadata from filename.
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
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
