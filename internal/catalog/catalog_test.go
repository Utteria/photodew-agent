// SPDX-License-Identifier: MIT
package catalog

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPickInstallWeightsAndSafeID(t *testing.T) {
	got := pickInstallWeights([]int{300, 400, 500, 700})
	if len(got) != 2 || got[0] != 400 || got[1] != 700 {
		t.Fatalf("expected [400 700], got %v", got)
	}
	if safeIDPattern.MatchString("../evil") {
		t.Fatal("path traversal id must be rejected")
	}
	if !safeIDPattern.MatchString("noto-sans-sc") {
		t.Fatal("valid font id rejected")
	}
}

func TestInstallRollbackOnCorruptBinaryAndPruneDeleted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(CatalogResponse{
				Version: 1,
				Total:   1,
				Fonts: []CatalogFont{{
					ID:       "bad-font",
					Family:   "Bad Font",
					Category: "sans-serif",
					Scripts:  []string{"latin"},
					Weights:  []int{400, 700},
					License:  "OFL-1.1",
				}},
			})
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not-a-valid-sfnt-binary"))
		}
	}))
	defer ts.Close()

	root := t.TempDir()
	recPath := filepath.Join(root, "installed.json")
	m := &Manager{
		mirrorBase:  ts.URL,
		installRoot: filepath.Join(root, "fonts"),
		recordPath:  recPath,
		client:      ts.Client(),
		installed:   make(map[string]InstalledRecord),
	}

	// Corrupt font binary must fail and leave no leftover directory or temp dir
	if _, err := m.Install("bad-font"); err == nil {
		t.Fatal("expected error installing corrupt font binary")
	}
	if _, err := os.Stat(filepath.Join(m.installRoot, "bad-font")); !os.IsNotExist(err) {
		t.Fatalf("expected no partial dest dir, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(m.installRoot, ".bad-font.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected temp dir cleaned up, err=%v", err)
	}

	// Manually deleted font record must be pruned on reload
	ghostPath := filepath.Join(m.installRoot, "ghost", "ghost-400.ttf")
	m.installed["ghost"] = InstalledRecord{ID: "ghost", Family: "Ghost", Files: []string{ghostPath}}
	m.saveInstalledLocked()
	m2 := &Manager{
		mirrorBase:  ts.URL,
		installRoot: m.installRoot,
		recordPath:  recPath,
		client:      ts.Client(),
		installed:   make(map[string]InstalledRecord),
	}
	m2.loadInstalled()
	if len(m2.InstalledIDs()) != 0 {
		t.Fatalf("expected ghost record pruned, got %v", m2.InstalledIDs())
	}
}

func TestImportValidationAndRecentDownloads(t *testing.T) {
	root := t.TempDir()
	m := &Manager{
		installRoot: filepath.Join(root, "fonts"),
		installed:   make(map[string]InstalledRecord),
	}

	// Unsupported extension
	if _, err := m.ImportFontBytes("malware.exe", []byte("MZ")); err == nil {
		t.Fatal("expected error for unsupported extension")
	}

	// Corrupt TTF
	if _, err := m.ImportFontBytes("broken.ttf", []byte("not-sfnt")); err == nil {
		t.Fatal("expected error for invalid TTF bytes")
	}

	// Zip with traversal entry and no valid fonts
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, _ := zw.Create("../escape.ttf")
	_, _ = fw.Write([]byte("not-sfnt"))
	_ = zw.Close()
	if _, err := m.ImportFontBytes("evil.zip", zipBuf.Bytes()); err == nil {
		t.Fatal("expected error for zip-slip / empty valid fonts archive")
	}

	// Recent downloads scanner: only zips actually containing .ttf/.otf should be listed
	dlDir := filepath.Join(root, "Downloads")
	_ = os.MkdirAll(dlDir, 0o755)
	var validFontZip bytes.Buffer
	zw2 := zip.NewWriter(&validFontZip)
	f2, _ := zw2.Create("AlibabaPuHuiTi-3/Regular.ttf")
	_, _ = f2.Write([]byte("dummy"))
	_ = zw2.Close()
	_ = os.WriteFile(filepath.Join(dlDir, "NewFont.zip"), validFontZip.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(dlDir, "random-docs.zip"), zipBuf.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(dlDir, "notes.txt"), []byte("ignore"), 0o644)
	items := RecentDownloadedFonts(dlDir, 15*time.Minute)
	if len(items) != 1 || items[0].Name != "NewFont.zip" {
		t.Fatalf("expected [NewFont.zip], got %+v", items)
	}
}
