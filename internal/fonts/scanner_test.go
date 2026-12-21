// SPDX-License-Identifier: MIT
package fonts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

func TestDefaultFontDirsNonEmpty(t *testing.T) {
	dirs := DefaultFontDirs()
	if len(dirs) == 0 {
		t.Fatal("expected DefaultFontDirs to return at least one platform font directory")
	}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			t.Fatalf("DefaultFontDirs returned empty path in %v", dirs)
		}
	}
}

func TestInspectDiscoveryDeduplicationAndSorting(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	subA := filepath.Join(dirA, "nested")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}

	// Valid SFNT Regular + Bold in dirA
	regPath := filepath.Join(dirA, "Go-Regular.ttf")
	boldPath := filepath.Join(subA, "Go-Bold.ttf")
	if err := os.WriteFile(regPath, goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boldPath, gobold.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	// Duplicate Go Regular in dirB must be deduplicated by (family, style)
	if err := os.WriteFile(filepath.Join(dirB, "Go-Regular-Copy.ttf"), goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	// Corrupt TTF falls back to cleaned filename
	if err := os.WriteFile(filepath.Join(dirA, "Alpha_Fallback.ttf"), []byte("not-an-sfnt"), 0o644); err != nil {
		t.Fatal(err)
	}
	// WOFF2 file discovered via filename fallback
	if err := os.WriteFile(filepath.Join(dirB, "Zeta_Web.woff2"), []byte("wOF2dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hidden dotfiles and unsupported extensions must be ignored
	if err := os.WriteFile(filepath.Join(dirA, ".hidden.ttf"), goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "readme.txt"), []byte("ignore me"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{
		defaultDirs: []string{dirA, dirB},
		byRef:       make(map[string]FontEntry),
	}
	count := reg.Refresh()
	if count != 4 {
		t.Fatalf("expected 4 deduplicated fonts (Alpha Fallback, Go Bold, Go Regular, Zeta Web), got %d: %+v", count, reg.List())
	}

	list := reg.List()
	// Check case-insensitive family + style sort order
	wantOrder := []struct {
		family string
		style  string
		format string
	}{
		{"Alpha Fallback", "Regular", "ttf"},
		{"Go", "Bold", "ttf"},
		{"Go", "Regular", "ttf"},
		{"Zeta Web", "Regular", "woff2"},
	}
	for i, w := range wantOrder {
		got := list[i]
		if got.Family != w.family || got.Style != w.style || got.Format != w.format {
			t.Errorf("index %d: got (%q, %q, %q), want (%q, %q, %q)", i, got.Family, got.Style, got.Format, w.family, w.style, w.format)
		}
		if !strings.HasPrefix(got.FontRef, "f_") || len(got.FontRef) != 18 {
			t.Errorf("unexpected FontRef format: %q", got.FontRef)
		}
		if !got.Previewable || got.Embeddable == nil || !*got.Embeddable {
			t.Errorf("expected previewable & embeddable font entry: %+v", got)
		}
	}

	// SFNT PostscriptName must be parsed for real TTF
	if list[2].PostscriptName == nil || *list[2].PostscriptName == "" {
		t.Errorf("expected non-empty PostscriptName for Go Regular, got %+v", list[2])
	}

	// JSON marshaling must NEVER leak local filesystem paths
	rawJSON, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), dirA) || strings.Contains(string(rawJSON), dirB) {
		t.Fatalf("JSON output leaked local filesystem path: %s", string(rawJSON))
	}

	// ReadFontFile returns exact bytes for valid ref and false for unknown/deleted ref
	data, entry, ok := reg.ReadFontFile(list[2].FontRef)
	if !ok || !bytes.Equal(data, goregular.TTF) || entry.Family != "Go" {
		t.Fatalf("ReadFontFile failed: ok=%v len=%d entry=%+v", ok, len(data), entry)
	}
	if _, _, ok := reg.ReadFontFile("f_doesnotexist00"); ok {
		t.Fatal("expected unknown fontRef to return ok=false")
	}
	if err := os.Remove(regPath); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := reg.ReadFontFile(list[2].FontRef); ok {
		t.Fatal("expected deleted font file to return ok=false")
	}
}

func TestRegistryAddRemovePersistDirs(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	customDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(customDir, "Go-Regular.ttf"), goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	notADir := filepath.Join(cfgDir, "file.txt")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{
		configPath: cfgPath,
		byRef:      make(map[string]FontEntry),
	}

	// Validation errors
	if _, err := reg.AddDir("   "); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := reg.AddDir(filepath.Join(cfgDir, "nonexistent-dir")); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
	if _, err := reg.AddDir(notADir); err == nil {
		t.Fatal("expected error when path is a regular file")
	}

	// Add valid custom dir and verify scan + dedup on repeat add + persistence
	n, err := reg.AddDir(customDir)
	if err != nil || n != 1 {
		t.Fatalf("AddDir failed: n=%d err=%v", n, err)
	}
	n2, err := reg.AddDir(customDir)
	if err != nil || n2 != 1 || len(reg.CustomDirs()) != 1 {
		t.Fatalf("duplicate AddDir should not duplicate custom dir: n=%d dirs=%v err=%v", n2, reg.CustomDirs(), err)
	}

	loaded := loadPersistedDirs(cfgPath)
	if len(loaded) != 1 || loaded[0] != filepath.Clean(customDir) {
		t.Fatalf("expected persisted custom dir %q, got %v", customDir, loaded)
	}

	// RemoveDir clears fonts and updates persisted config
	afterRemove := reg.RemoveDir(customDir)
	if afterRemove != 0 || len(reg.CustomDirs()) != 0 {
		t.Fatalf("expected 0 fonts and 0 custom dirs after RemoveDir, got count=%d dirs=%v", afterRemove, reg.CustomDirs())
	}
	if persistedAfter := loadPersistedDirs(cfgPath); len(persistedAfter) != 0 {
		t.Fatalf("expected persisted dirs to be empty after RemoveDir, got %v", persistedAfter)
	}
}

func TestCleanDirPathAndMimeForFormat(t *testing.T) {
	if cleanDirPath("   ") != "" {
		t.Fatal("expected empty string for whitespace path")
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := cleanDirPath("~"); got != filepath.Clean(home) {
			t.Errorf("cleanDirPath(~) = %q, want %q", got, filepath.Clean(home))
		}
		if got := cleanDirPath("~/Fonts"); got != filepath.Join(home, "Fonts") {
			t.Errorf("cleanDirPath(~/Fonts) = %q, want %q", got, filepath.Join(home, "Fonts"))
		}
	}

	cases := map[string]string{
		"otf":   "font/otf",
		"OTF":   "font/otf",
		"woff2": "font/woff2",
		"woff":  "font/woff",
		"ttf":   "font/ttf",
		"":      "font/ttf",
	}
	for format, want := range cases {
		if got := MimeForFormat(format); got != want {
			t.Errorf("MimeForFormat(%q) = %q, want %q", format, got, want)
		}
	}
}
