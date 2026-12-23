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
	"net/url"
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

func TestCatalogInstallUninstallFullLifecycle(t *testing.T) {
	regSum := sha256.Sum256(goregular.TTF)
	regSHA := hex.EncodeToString(regSum[:])
	boldSum := sha256.Sum256(gobold.TTF)
	boldSHA := hex.EncodeToString(boldSum[:])

	missingBold := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(CatalogResponse{
				Version: 1,
				Total:   2,
				Fonts: []CatalogFont{
					{
						ID:       "go-sans",
						Family:   "Go Sans",
						Category: "sans-serif",
						Scripts:  []string{"latin"},
						Weights:  []int{300, 400, 700},
						License:  "MIT",
					},
					{
						ID:       "go-single",
						Family:   "Go Single",
						Category: "sans-serif",
						Scripts:  []string{"latin"},
						Weights:  []int{400, 700},
						License:  "OFL-1.1",
					},
				},
			})
		case "/official.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"fonts": []OfficialFont{{
					ID:          "mirror-official",
					Family:      "Mirror Official",
					Category:    "sans-serif",
					Scripts:     []string{"latin"},
					Weights:     []int{400},
					License:     "Commercial Free",
					OfficialURL: "https://example.com/official",
				}},
			})
		case "/download/go-sans/400.ttf", "/download/go-single/400.ttf":
			w.Header().Set("X-Font-SHA256", regSHA)
			_, _ = w.Write(goregular.TTF)
		case "/download/go-sans/700.ttf":
			w.Header().Set("X-Font-SHA256", boldSHA)
			_, _ = w.Write(gobold.TTF)
		case "/download/go-single/700.ttf":
			if missingBold {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-Font-SHA256", boldSHA)
			_, _ = w.Write(gobold.TTF)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	root := t.TempDir()
	recPath := filepath.Join(root, "installed-fonts.json")
	installRoot := filepath.Join(root, "fonts")

	m := &Manager{
		mirrorBase:  ts.URL,
		installRoot: installRoot,
		recordPath:  recPath,
		client:      ts.Client(),
		installed:   make(map[string]InstalledRecord),
	}

	// 1. Multi-weight Install (400 + 700) writes both TTFs, LICENSE.txt, and persists record
	rec, err := m.Install("go-sans")
	if err != nil {
		t.Fatalf("Install(go-sans) failed: %v", err)
	}
	if len(rec.Files) != 2 || len(rec.RegistryNames) != 2 {
		t.Fatalf("expected 2 installed weights and 2 registry names, got %+v", rec)
	}
	for _, f := range rec.Files {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("expected installed font file %s to exist: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(installRoot, "go-sans", "LICENSE.txt")); err != nil {
		t.Fatalf("expected LICENSE.txt alongside installed font: %v", err)
	}

	// 2. Fresh Manager reloading persisted installed-fonts.json sees go-sans
	mReload := &Manager{
		mirrorBase:  ts.URL,
		installRoot: installRoot,
		recordPath:  recPath,
		client:      ts.Client(),
		installed:   make(map[string]InstalledRecord),
	}
	mReload.loadInstalled()
	ids := mReload.InstalledIDs()
	if len(ids) != 1 || ids[0] != "go-sans" {
		t.Fatalf("expected reloaded installed IDs [go-sans], got %v", ids)
	}

	// 3. Secondary weight 404 is tolerated when primary weight succeeds
	missingBold = true
	recSingle, err := m.Install("go-single")
	if err != nil {
		t.Fatalf("Install(go-single) with missing secondary 700 should succeed: %v", err)
	}
	if len(recSingle.Files) != 1 {
		t.Fatalf("expected 1 installed weight for go-single, got %+v", recSingle)
	}

	// 4. Re-install cleanly replaces directory with no .tmp leftover
	if _, err := m.Install("go-sans"); err != nil {
		t.Fatalf("re-install go-sans failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installRoot, ".go-sans.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected no leftover tmp dir after re-install, err=%v", err)
	}

	// 5. Uninstall removes files, directory, and persisted record
	if err := m.Uninstall("go-sans"); err != nil {
		t.Fatalf("Uninstall(go-sans) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installRoot, "go-sans")); !os.IsNotExist(err) {
		t.Fatalf("expected go-sans directory removed after Uninstall, err=%v", err)
	}
	for _, id := range m.InstalledIDs() {
		if id == "go-sans" {
			t.Fatal("go-sans should be removed from InstalledIDs after Uninstall")
		}
	}

	// 6. Invalid IDs & missing catalog IDs fail cleanly
	if _, err := m.Install("../evil"); err == nil {
		t.Fatal("expected invalid id error on Install")
	}
	if err := m.Uninstall("../evil"); err == nil {
		t.Fatal("expected invalid id error on Uninstall")
	}
	if _, err := m.Install("not-in-catalog"); err == nil {
		t.Fatal("expected not-found error for unknown font id")
	}

	// 7. FetchOfficialFonts reads mirror and falls back to curated when mirror unavailable
	off := m.FetchOfficialFonts(true)
	if len(off) != 1 || off[0].ID != "mirror-official" {
		t.Fatalf("expected mirror official font, got %+v", off)
	}
	ts.Close()
	fallbackOff := m.FetchOfficialFonts(true)
	if len(fallbackOff) == 0 {
		t.Fatal("expected CuratedOfficialFonts fallback when mirror is unreachable")
	}
}

func TestCatalogLoopbackOverrideAndFaultInjection(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog.json" {
			_ = json.NewEncoder(w).Encode(CatalogResponse{
				Version: 1,
				Total:   1,
				Fonts: []CatalogFont{{
					ID:      "loopback-font",
					Family:  "Loopback Font",
					Weights: []int{400},
					License: "OFL-1.1",
				}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	// 1. Valid loopback 127.0.0.1:<port> override is accepted
	t.Setenv("PHOTODEW_CATALOG_MIRROR_URL", ts.URL)
	m := NewManager(DefaultMirrorBase)
	if m.mirrorBase != ts.URL {
		t.Fatalf("expected loopback mirrorBase %q, got %q", ts.URL, m.mirrorBase)
	}
	cat, err := m.FetchCatalog(true)
	if err != nil {
		t.Fatalf("FetchCatalog via loopback override failed: %v", err)
	}
	if len(cat.Fonts) != 1 || cat.Fonts[0].ID != "loopback-font" {
		t.Fatalf("unexpected loopback catalog response: %+v", cat)
	}

	// 2. Non-loopback / malformed overrides MUST be rejected fail-closed
	badOverrides := []string{
		"http://evil.example",
		"http://evil.example:8080",
		"https://evil.example",
		"http://127.0.0.1.evil.com:8080",
		"http://169.254.169.254:80",
		"http://127.0.0.1", // missing explicit port
		"ftp://127.0.0.1:8080",
	}
	for _, raw := range badOverrides {
		t.Setenv("PHOTODEW_CATALOG_MIRROR_URL", raw)
		badMgr := NewManager(DefaultMirrorBase)
		if badMgr.mirrorBase != DefaultMirrorBase {
			t.Errorf("override %q must NOT overwrite mirrorBase (got %q)", raw, badMgr.mirrorBase)
		}
		if _, err := badMgr.FetchCatalog(true); err == nil {
			t.Errorf("override %q: expected FetchCatalog to fail closed, got nil error", raw)
		}
	}
}

func TestCuratedOfficialFontsURLsAreDedicatedHTTPS(t *testing.T) {
	fonts := CuratedOfficialFonts()
	if len(fonts) == 0 {
		t.Fatal("expected non-empty CuratedOfficialFonts")
	}
	bannedGenericHosts := map[string]bool{
		"douyin.com":       true,
		"www.douyin.com":   true,
		"dingtalk.com":     true,
		"www.dingtalk.com": true,
	}
	for _, f := range fonts {
		u, err := url.Parse(f.OfficialURL)
		if err != nil {
			t.Fatalf("official font %s has invalid URL %q: %v", f.ID, f.OfficialURL, err)
		}
		if u.Scheme != "https" {
			t.Errorf("official font %s must use https://, got %q", f.ID, f.OfficialURL)
		}
		host := strings.ToLower(u.Hostname())
		if bannedGenericHosts[host] {
			t.Errorf("official font %s must not point to generic app homepage %q", f.ID, f.OfficialURL)
		}
		trimmedPath := strings.Trim(u.Path, "/")
		if trimmedPath == "" && !strings.HasPrefix(host, "fonts.") {
			t.Errorf("official font %s points to generic root homepage %q", f.ID, f.OfficialURL)
		}
	}
}
