// SPDX-License-Identifier: MIT
package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.4.7", "0.5.0", -1},
		{"v0.5.0", "0.5.1", -1},
		{"0.5.1", "0.5.1", 0},
		{"1.0.0", "0.9.9", 1},
		{"0.5.1-beta.1", "0.5.1", 0},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckAndVerifySHA256(t *testing.T) {
	payload := []byte("fake-signed-dmg-payload-bytes")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	var serverURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.6.0",
			HTMLURL: "https://github.com/Utteria/photodew-agent/releases/tag/v0.6.0",
			Assets: []githubAsset{
				{Name: "PhotoDew-Agent-macos-arm64.dmg", BrowserDownloadURL: serverURL + "/asset.dmg"},
				{Name: "SHA256SUMS.txt", BrowserDownloadURL: serverURL + "/SHA256SUMS.txt"},
			},
		})
	})
	mux.HandleFunc("/asset.dmg", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	})
	badChecksum := false
	mux.HandleFunc("/SHA256SUMS.txt", func(w http.ResponseWriter, _ *http.Request) {
		if badChecksum {
			_, _ = w.Write([]byte("0000000000000000000000000000000000000000000000000000000000000000  PhotoDew-Agent-macos-arm64.dmg\n"))
			return
		}
		_, _ = w.Write([]byte(validHash + "  PhotoDew-Agent-macos-arm64.dmg\n"))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()
	serverURL = ts.URL

	m := NewManager("0.5.1")
	m.releaseAPI = ts.URL + "/latest"
	m.client = ts.Client()
	m.goos = "darwin"
	m.goarch = "arm64"
	m.allowInsecureHTTP = true
	m.allowedDownloadHosts = map[string]bool{"127.0.0.1": true}

	st, err := m.Check(true)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "0.6.0" {
		t.Fatalf("expected updateAvailable=true latest=0.6.0, got %+v", st)
	}

	// Valid checksum must succeed
	p, err := m.downloadAndVerify(st)
	if err != nil {
		t.Fatalf("downloadAndVerify valid checksum failed: %v", err)
	}
	_ = os.RemoveAll(p)

	// Tampered checksum must fail closed
	badChecksum = true
	if _, err := m.downloadAndVerify(st); err == nil {
		t.Fatal("expected checksum mismatch error for tampered payload")
	}
}

func TestCheckViaRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/Utteria/photodew-agent/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://github.com/Utteria/photodew-agent/releases/tag/v0.5.9", http.StatusFound)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	m := NewManager("0.5.1")
	m.releaseAPI = ts.URL + "/Utteria/photodew-agent/releases/latest"
	m.client = ts.Client()
	m.goos = "darwin"
	m.goarch = "arm64"

	st, err := m.Check(true)
	if err != nil {
		t.Fatalf("Check via redirect failed: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "0.5.9" {
		t.Fatalf("expected updateAvailable=true latest=0.5.9, got %+v", st)
	}
	wantAssetURL := "https://github.com/Utteria/photodew-agent/releases/download/v0.5.9/PhotoDew-Agent-macos-arm64.dmg"
	if st.AssetURL != wantAssetURL {
		t.Fatalf("expected assetURL %q, got %q", wantAssetURL, st.AssetURL)
	}
	wantSumsURL := "https://github.com/Utteria/photodew-agent/releases/download/v0.5.9/SHA256SUMS.txt"
	if st.ChecksumsURL != wantSumsURL {
		t.Fatalf("expected checksumsURL %q, got %q", wantSumsURL, st.ChecksumsURL)
	}
}

func TestUpdaterFailClosedChecksums(t *testing.T) {
	payload := []byte("update-binary-payload")
	sumsMode := "missing_entry"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset.dmg":
			_, _ = w.Write(payload)
		case "/SHA256SUMS.txt":
			if sumsMode == "http500" {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  other-asset.dmg\n"))
		}
	}))
	defer ts.Close()

	m := NewManager("0.5.1")
	m.goos = "darwin"
	m.goarch = "arm64"
	m.allowInsecureHTTP = true
	m.allowedDownloadHosts = map[string]bool{"127.0.0.1": true}

	// 1. Empty ChecksumsURL must fail closed
	if p, err := m.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     ts.URL + "/asset.dmg",
		ChecksumsURL: "",
	}); err == nil || !strings.Contains(err.Error(), "checksums URL") {
		_ = os.RemoveAll(filepath.Dir(p))
		t.Fatalf("expected checksums URL error when ChecksumsURL is empty, got err=%v", err)
	}

	// 2. Non-200 ChecksumsURL fetch must fail closed
	sumsMode = "http500"
	if p, err := m.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     ts.URL + "/asset.dmg",
		ChecksumsURL: ts.URL + "/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "checksums HTTP 500") {
		_ = os.RemoveAll(filepath.Dir(p))
		t.Fatalf("expected checksums HTTP 500 error, got err=%v", err)
	}

	// 3. Missing asset entry in SHA256SUMS.txt must fail closed
	sumsMode = "missing_entry"
	if p, err := m.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     ts.URL + "/asset.dmg",
		ChecksumsURL: ts.URL + "/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "missing SHA-256") {
		_ = os.RemoveAll(filepath.Dir(p))
		t.Fatalf("expected missing SHA-256 error, got err=%v", err)
	}
}

func TestUpdaterURLAndRedirectAllowlist(t *testing.T) {
	payload := []byte("evil-binary")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer httpTarget.Close()

	// TLS server that redirects to plain HTTP (downgrade) or disallowed host
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(validHash + "  PhotoDew-Agent-macos-arm64.dmg\n"))
		case "/downgrade":
			http.Redirect(w, r, httpTarget.URL+"/asset.dmg", http.StatusFound)
		case "/evil-redirect":
			http.Redirect(w, r, "https://evil.example.com/asset.dmg", http.StatusFound)
		}
	}))
	defer tlsSrv.Close()

	// Default production manager must reject non-allowlisted hosts and plain HTTP URLs
	m := NewManager("0.5.1")
	m.goos = "darwin"
	m.goarch = "arm64"
	if _, err := m.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     "http://downloads.photodew.com/agent/PhotoDew-Agent-macos-arm64.dmg",
		ChecksumsURL: "https://downloads.photodew.com/agent/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "disallowed URL scheme") {
		t.Fatalf("expected plain HTTP AssetURL to be rejected by scheme allowlist, got %v", err)
	}
	if _, err := m.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     "https://evil.example.com/PhotoDew-Agent-macos-arm64.dmg",
		ChecksumsURL: "https://downloads.photodew.com/agent/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "disallowed download host") {
		t.Fatalf("expected disallowed host AssetURL to be rejected, got %v", err)
	}

	// TLS server serving a redirect to HTTP (HTTPS->HTTP downgrade) must be blocked
	mTLS := NewManager("0.5.1")
	mTLS.client = tlsSrv.Client()
	mTLS.goos = "darwin"
	mTLS.goarch = "arm64"
	mTLS.allowedDownloadHosts = map[string]bool{"127.0.0.1": true}
	if p, err := mTLS.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     tlsSrv.URL + "/downgrade",
		ChecksumsURL: tlsSrv.URL + "/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "downgrade") {
		_ = os.RemoveAll(filepath.Dir(p))
		t.Fatalf("expected HTTPS->HTTP redirect downgrade to be blocked, got %v", err)
	}

	// TLS server serving a redirect to a disallowed host must be blocked
	if p, err := mTLS.downloadAndVerify(Status{
		AssetName:    "PhotoDew-Agent-macos-arm64.dmg",
		AssetURL:     tlsSrv.URL + "/evil-redirect",
		ChecksumsURL: tlsSrv.URL + "/SHA256SUMS.txt",
	}); err == nil || !strings.Contains(err.Error(), "disallowed download host") {
		_ = os.RemoveAll(filepath.Dir(p))
		t.Fatalf("expected redirect to disallowed host to be blocked, got %v", err)
	}
}

func TestUpdaterNoShellInjection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell injection test applies to unix")
	}
	markerDir := t.TempDir()
	markerFile := filepath.Join(markerDir, "pwned")

	stageDir := filepath.Join(t.TempDir(), "x$(touch "+markerFile+")y")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeAsset := filepath.Join(stageDir, "PhotoDew-Agent-macos-arm64.dmg")
	if err := os.WriteFile(fakeAsset, []byte("not-a-dmg"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewManager("0.5.1")
	m.goos = "darwin"
	m.goarch = "arm64"
	_ = m.installAndRelaunch(fakeAsset)

	// Wait briefly for the spawned /bin/sh child to evaluate its prologue/command
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(markerFile); err == nil {
			t.Fatalf("POSIX shell injection occurred: marker file %s was created!", markerFile)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestUpdaterLoopbackOverrideAndFaultInjection(t *testing.T) {
	payload := []byte("hermetic-updater-dmg-bytes")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	var serverURL string
	tamperSums := false
	assetTarget := ""
	mux := http.NewServeMux()
	mux.HandleFunc("/updater/latest.json", func(w http.ResponseWriter, _ *http.Request) {
		aURL := assetTarget
		if aURL == "" {
			aURL = serverURL + "/updater/PhotoDew-Agent-macos-arm64.dmg"
		}
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v9.9.9",
			HTMLURL: "https://github.com/Utteria/photodew-agent/releases/tag/v9.9.9",
			Assets: []githubAsset{
				{Name: "PhotoDew-Agent-macos-arm64.dmg", BrowserDownloadURL: aURL},
				{Name: "SHA256SUMS.txt", BrowserDownloadURL: serverURL + "/updater/SHA256SUMS.txt"},
			},
		})
	})
	mux.HandleFunc("/updater/PhotoDew-Agent-macos-arm64.dmg", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	})
	mux.HandleFunc("/updater/SHA256SUMS.txt", func(w http.ResponseWriter, _ *http.Request) {
		h := validHash
		if tamperSums {
			h = strings.Repeat("f", 64)
		}
		_, _ = w.Write([]byte(h + "  PhotoDew-Agent-macos-arm64.dmg\n"))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	serverURL = ts.URL

	// 1. Valid loopback PHOTODEW_UPDATER_MANIFEST_URL works and still enforces fail-closed checksum & host allowlist
	t.Setenv("PHOTODEW_UPDATER_MANIFEST_URL", ts.URL+"/updater/latest.json")
	m := NewManager("0.5.1")
	m.goos = "darwin"
	m.goarch = "arm64"
	st, err := m.Check(true)
	if err != nil {
		t.Fatalf("Check via loopback override failed: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "9.9.9" {
		t.Fatalf("expected v9.9.9 available, got %+v", st)
	}
	p, err := m.downloadAndVerify(st)
	if err != nil {
		t.Fatalf("downloadAndVerify valid loopback payload failed: %v", err)
	}
	_ = os.RemoveAll(filepath.Dir(p))

	// Tampered checksum STILL fails closed under loopback override AND Check(false) preserves error state for UI polling
	tamperSums = true
	if pBad, err := m.downloadAndVerify(st); err == nil {
		_ = os.RemoveAll(filepath.Dir(pBad))
		t.Fatal("expected tampered SHA256SUMS to fail closed under loopback override")
	}
	m.setState("idle", "")
	if err := m.Apply(); err != nil {
		t.Fatalf("Apply failed to start: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var errSt Status
	for time.Now().Before(deadline) {
		errSt, err = m.Check(false)
		if err != nil {
			t.Fatalf("Check(false) during/after Apply failed: %v", err)
		}
		if errSt.State == "error" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if errSt.State != "error" || !strings.Contains(strings.ToLower(errSt.Error), "checksum") {
		t.Fatalf("expected Check(false) to preserve checksum error state, got %+v", errSt)
	}
	tamperSums = false

	// External host asset URL STILL rejected even under loopback override
	m.setState("idle", "")
	assetTarget = "http://evil.example/PhotoDew-Agent-macos-arm64.dmg"
	stEvil, err := m.Check(true)
	if err != nil {
		t.Fatalf("Check with external asset URL failed: %v", err)
	}
	if stEvil.AssetURL != assetTarget {
		t.Fatalf("expected stEvil.AssetURL=%q, got %q", assetTarget, stEvil.AssetURL)
	}
	if pEvil, err := m.downloadAndVerify(stEvil); err == nil {
		_ = os.RemoveAll(filepath.Dir(pEvil))
		t.Fatal("expected external asset URL to be rejected under loopback override")
	}
	assetTarget = ""

	// 2. Non-loopback / malformed PHOTODEW_UPDATER_MANIFEST_URL MUST be rejected fail-closed
	badOverrides := []string{
		"http://evil.example/latest.json",
		"http://evil.example:8080/latest.json",
		"https://evil.example/latest.json",
		"http://127.0.0.1.evil.com:8080/latest.json",
		"http://169.254.169.254:80/latest.json",
		"http://127.0.0.1/latest.json", // missing explicit port
	}
	for _, raw := range badOverrides {
		t.Setenv("PHOTODEW_UPDATER_MANIFEST_URL", raw)
		badMgr := NewManager("0.5.1")
		if badMgr.releaseAPI != DefaultLatestReleaseURL {
			t.Errorf("override %q must NOT overwrite releaseAPI (got %q)", raw, badMgr.releaseAPI)
		}
		if badMgr.allowInsecureHTTP {
			t.Errorf("override %q must NOT enable allowInsecureHTTP", raw)
		}
		if _, err := badMgr.Check(true); err == nil {
			t.Errorf("override %q: expected Check to fail closed, got nil error", raw)
		}
	}
}
