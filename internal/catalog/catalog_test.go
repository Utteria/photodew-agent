// SPDX-License-Identifier: MIT
package catalog

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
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

func TestCatalogInstallRequiresXFontSHA256FailClosed(t *testing.T) {
	ttfBytes := goregular.TTF
	sum := sha256.Sum256(ttfBytes)
	validSHA := hex.EncodeToString(sum[:])

	headerMode := "missing"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(CatalogResponse{
				Version: 1,
				Total:   1,
				Fonts: []CatalogFont{{
					ID:       "go-regular",
					Family:   "Go Regular",
					Category: "sans-serif",
					Scripts:  []string{"latin"},
					Weights:  []int{400},
					License:  "MIT",
				}},
			})
		default:
			if headerMode == "valid" {
				w.Header().Set("X-Font-SHA256", validSHA)
			} else if headerMode == "wrong" {
				w.Header().Set("X-Font-SHA256", strings.Repeat("0", 64))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(ttfBytes)
		}
	}))
	defer ts.Close()

	root := t.TempDir()
	m := &Manager{
		mirrorBase:  ts.URL,
		installRoot: filepath.Join(root, "fonts"),
		recordPath:  filepath.Join(root, "installed.json"),
		client:      ts.Client(),
		installed:   make(map[string]InstalledRecord),
	}

	// 1. Missing X-Font-SHA256 must fail closed
	headerMode = "missing"
	if _, err := m.Install("go-regular"); err == nil {
		t.Fatal("expected Install to fail closed when X-Font-SHA256 header is missing")
	}

	// 2. Wrong X-Font-SHA256 must fail closed
	headerMode = "wrong"
	if _, err := m.Install("go-regular"); err == nil {
		t.Fatal("expected Install to fail closed when X-Font-SHA256 header mismatches")
	}

	// 3. Valid X-Font-SHA256 must succeed
	headerMode = "valid"
	rec, err := m.Install("go-regular")
	if err != nil {
		t.Fatalf("expected Install with valid X-Font-SHA256 to succeed, got: %v", err)
	}
	if len(rec.Files) != 1 {
		t.Fatalf("expected 1 installed font file, got %+v", rec)
	}
}

func TestImportZip256MiBCapAndManifestUninstall(t *testing.T) {
	// 1. 4 entries x 70 MiB of zeros = 280 MiB (>256 MiB total cap, each <= 80 MiB single-file limit)
	var bombBuf bytes.Buffer
	zw := zip.NewWriter(&bombBuf)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestSpeed)
	})
	zeroMB := make([]byte, 1<<20)
	for i := 0; i < 4; i++ {
		fw, err := zw.Create("pack/font-" + string(rune('a'+i)) + ".ttf")
		if err != nil {
			t.Fatal(err)
		}
		for m := 0; m < 70; m++ {
			if _, err := fw.Write(zeroMB); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	m := &Manager{
		installRoot: filepath.Join(root, "fonts"),
		recordPath:  filepath.Join(root, "installed.json"),
		installed:   make(map[string]InstalledRecord),
	}
	_, err := m.ImportFontBytes("bomb.zip", bombBuf.Bytes())
	if err == nil || !strings.Contains(err.Error(), "256 MiB") {
		t.Fatalf("expected 256 MiB total zip extraction cap error, got: %v", err)
	}

	// 2. Imported multi-weight fonts must have distinct registry names and be recorded in manifest for uninstall
	var goodZip bytes.Buffer
	zw2 := zip.NewWriter(&goodZip)
	f1, _ := zw2.Create("Go-Regular.ttf")
	_, _ = f1.Write(goregular.TTF)
	f2, _ := zw2.Create("Go-Bold.ttf")
	_, _ = f2.Write(gobold.TTF)
	_ = zw2.Close()

	res, err := m.ImportFontBytes("go-pack.zip", goodZip.Bytes())
	if err != nil {
		t.Fatalf("ImportFontBytes valid zip failed: %v", err)
	}
	if len(res.InstalledFiles) != 2 {
		t.Fatalf("expected 2 imported files, got %d", len(res.InstalledFiles))
	}
	ids := m.InstalledIDs()
	if len(ids) == 0 {
		t.Fatal("expected imported fonts to be recorded in installed manifest")
	}
	for _, id := range ids {
		rec := m.installed[id]
		seenReg := make(map[string]bool)
		for _, rn := range rec.RegistryNames {
			if seenReg[rn] {
				t.Fatalf("duplicate registry name %q across weights", rn)
			}
			seenReg[rn] = true
		}
		if err := m.Uninstall(id); err != nil {
			t.Fatalf("Uninstall(%q) failed: %v", id, err)
		}
	}
	for _, f := range res.InstalledFiles {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("expected imported file %s to be removed on uninstall", f)
		}
	}
}
