// SPDX-License-Identifier: MIT
package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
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
