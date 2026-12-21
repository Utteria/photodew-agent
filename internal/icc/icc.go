// SPDX-License-Identifier: MIT
package icc

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
)

// ProfileEntry describes a locally installed ICC color profile exposed to PhotoDew.
// Filesystem paths are never exposed to web clients; clients reference profiles only by ProfileRef.
type ProfileEntry struct {
	ProfileRef  string `json:"profileRef"`
	Name        string `json:"name"`
	ColorSpace  string `json:"colorSpace"`  // RGB, CMYK, GRAY, LAB, etc.
	DeviceClass string `json:"deviceClass"` // display, output, input, colorspace, abstract
	SizeBytes   int64  `json:"sizeBytes"`
	path        string
}

type Registry struct {
	mu       sync.RWMutex
	dirs     []string
	profiles []ProfileEntry
	byRef    map[string]ProfileEntry
}

func DefaultProfileDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		dirs := []string{
			"/System/Library/ColorSync/Profiles",
			"/Library/ColorSync/Profiles",
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Library", "ColorSync", "Profiles"))
		}
		return dirs
	case "windows":
		winDir := os.Getenv("WINDIR")
		if winDir == "" {
			winDir = `C:\Windows`
		}
		return []string{
			filepath.Join(winDir, "System32", "spool", "drivers", "color"),
		}
	default:
		dirs := []string{
			"/usr/share/color/icc",
			"/usr/local/share/color/icc",
		}
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, ".local", "share", "icc"),
				filepath.Join(home, ".color", "icc"),
			)
		}
		return dirs
	}
}

func NewRegistry(extraDirs ...string) *Registry {
	dirs := DefaultProfileDirs()
	for _, d := range extraDirs {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			dirs = append(dirs, filepath.Clean(trimmed))
		}
	}
	r := &Registry{
		dirs:  dirs,
		byRef: make(map[string]ProfileEntry),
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

func (r *Registry) List() []ProfileEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProfileEntry, len(r.profiles))
	copy(out, r.profiles)
	return out
}

func (r *Registry) ReadProfile(ref string) ([]byte, ProfileEntry, bool) {
	r.mu.RLock()
	entry, ok := r.byRef[ref]
	r.mu.RUnlock()
	if !ok || entry.path == "" {
		return nil, ProfileEntry{}, false
	}
	data, err := os.ReadFile(entry.path)
	if err != nil {
		return nil, ProfileEntry{}, false
	}
	return data, entry, true
}

func (r *Registry) Refresh() int {
	dirs := r.Dirs()
	byRef := make(map[string]ProfileEntry)
	seenNames := make(map[string]struct{})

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
			if ext != ".icc" && ext != ".icm" {
				return nil
			}
			entry, ok := inspectProfileFile(p)
			if !ok {
				return nil
			}
			dedup := strings.ToLower(entry.Name + "|" + entry.ColorSpace)
			if _, exists := seenNames[dedup]; exists {
				return nil
			}
			seenNames[dedup] = struct{}{}
			byRef[entry.ProfileRef] = entry
			return nil
		})
	}

	list := make([]ProfileEntry, 0, len(byRef))
	for _, e := range byRef {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})

	r.mu.Lock()
	r.profiles = list
	r.byRef = byRef
	r.mu.Unlock()
	return len(list)
}

func inspectProfileFile(path string) (ProfileEntry, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() < 128 || info.Size() > 32*1024*1024 {
		return ProfileEntry{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 128 {
		return ProfileEntry{}, false
	}
	// Verify ICC magic signature "acsp" at bytes 36..40.
	if string(data[36:40]) != "acsp" {
		return ProfileEntry{}, false
	}

	deviceClass := mapDeviceClass(strings.TrimSpace(strings.Trim(string(data[12:16]), "\x00")))
	colorSpace := strings.TrimSpace(strings.Trim(string(data[16:20]), "\x00"))
	if colorSpace == "" {
		colorSpace = "RGB"
	}

	name := extractDescTag(data)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}

	sum := sha256.Sum256([]byte(path))
	ref := "icc_" + hex.EncodeToString(sum[:8])
	return ProfileEntry{
		ProfileRef:  ref,
		Name:        name,
		ColorSpace:  colorSpace,
		DeviceClass: deviceClass,
		SizeBytes:   info.Size(),
		path:        path,
	}, true
}

func mapDeviceClass(sig string) string {
	switch sig {
	case "mntr":
		return "display"
	case "prtr":
		return "output"
	case "scnr":
		return "input"
	case "spac":
		return "colorspace"
	case "abst":
		return "abstract"
	case "link":
		return "devicelink"
	default:
		return "profile"
	}
}

// extractDescTag parses ICC v2 ('desc') or ICC v4 ('mluc') description tags.
func extractDescTag(data []byte) string {
	if len(data) < 132 {
		return ""
	}
	tagCount := int(binary.BigEndian.Uint32(data[128:132]))
	if tagCount <= 0 || tagCount > 256 {
		return ""
	}
	for i := 0; i < tagCount; i++ {
		off := 132 + i*12
		if off+12 > len(data) {
			break
		}
		if string(data[off:off+4]) != "desc" {
			continue
		}
		tagOff := uint64(binary.BigEndian.Uint32(data[off+4 : off+8]))
		tagSize := uint64(binary.BigEndian.Uint32(data[off+8 : off+12]))
		if tagOff < 128 || tagSize < 12 || tagOff+tagSize > uint64(len(data)) {
			return ""
		}
		raw := data[tagOff : tagOff+tagSize]
		tagType := string(raw[0:4])
		if tagType == "desc" && len(raw) >= 12 {
			asciiLen := uint64(binary.BigEndian.Uint32(raw[8:12]))
			if asciiLen > 0 && 12+asciiLen <= uint64(len(raw)) {
				return strings.TrimSpace(strings.TrimRight(string(raw[12:12+asciiLen]), "\x00"))
			}
		}
		if tagType == "mluc" && len(raw) >= 28 {
			recCount := int(binary.BigEndian.Uint32(raw[8:12]))
			recSize := int(binary.BigEndian.Uint32(raw[12:16]))
			if recSize < 12 {
				recSize = 12
			}
			if recCount > 64 {
				recCount = 64
			}
			var firstValid string
			for r := 0; r < recCount; r++ {
				rOff := 16 + r*recSize
				if rOff+12 > len(raw) {
					break
				}
				lang := strings.ToLower(string(raw[rOff : rOff+2]))
				country := strings.ToUpper(string(raw[rOff+2 : rOff+4]))
				strLen := uint64(binary.BigEndian.Uint32(raw[rOff+4 : rOff+8]))
				strOff := uint64(binary.BigEndian.Uint32(raw[rOff+8 : rOff+12]))
				if strLen < 2 || strOff < 16 || strOff+strLen > uint64(len(raw)) {
					continue
				}
				u16 := make([]uint16, strLen/2)
				for j := range u16 {
					u16[j] = binary.BigEndian.Uint16(raw[strOff+uint64(j*2) : strOff+uint64(j*2)+2])
				}
				decoded := strings.TrimSpace(strings.TrimRight(string(utf16.Decode(u16)), "\x00"))
				if decoded == "" {
					continue
				}
				if lang == "en" && country == "US" {
					return decoded
				}
				if firstValid == "" || lang == "en" {
					firstValid = decoded
				}
			}
			if firstValid != "" {
				return firstValid
			}
		}
	}
	return ""
}
