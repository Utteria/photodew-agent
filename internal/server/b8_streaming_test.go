// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/icc"
	"github.com/Utteria/photodew-agent/internal/models"
	"github.com/Utteria/photodew-agent/internal/workspace"
)

func buildMinimalTestICC(name string) []byte {
	buf := make([]byte, 256)
	copy(buf[12:16], "mntr")
	copy(buf[16:20], "RGB ")
	copy(buf[36:40], "acsp")
	// 1 tag: 'desc' at offset 144, size 64
	buf[131] = 1
	copy(buf[132:136], "desc")
	buf[139] = 144
	buf[143] = 64
	copy(buf[144:148], "desc")
	buf[155] = byte(len(name) + 1)
	copy(buf[156:], name)
	return buf
}

func assertBinarySecurityHeaders(t *testing.T, label string, h http.Header) {
	t.Helper()
	if got := h.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("%s: expected CSP sandbox header, got %q", label, got)
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("%s: expected X-Content-Type-Options: nosniff, got %q", label, got)
	}
	if got := h.Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("%s: expected Content-Disposition: attachment, got %q", label, got)
	}
}

func TestStreamingBinaryAndWorkspaceRoutes(t *testing.T) {
	token := "stream-test-secret-0123456789ab"
	base := t.TempDir()

	// Seed font, ICC, asset, model, workspace files
	fontDir := filepath.Join(base, "fonts")
	iccDir := filepath.Join(base, "icc")
	assetDir := filepath.Join(base, "assets")
	modelDir := filepath.Join(base, "models")
	wsDir := filepath.Join(base, "ws")
	for _, d := range []string{fontDir, iccDir, assetDir, modelDir, wsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	fontBytes := []byte("wOF2-mock-streaming-font-binary-payload-0123456789")
	fontPath := filepath.Join(fontDir, "StreamTestFont.woff2")
	if err := os.WriteFile(fontPath, fontBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fontSum := sha256.Sum256(fontBytes)
	wantFontSHA := hex.EncodeToString(fontSum[:])

	iccBytes := buildMinimalTestICC("StreamTestRGB")
	if err := os.WriteFile(filepath.Join(iccDir, "stream-test.icc"), iccBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	assetBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`)
	if err := os.WriteFile(filepath.Join(assetDir, "vector.svg"), assetBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	modelBytes := []byte("mock-onnx-streaming-model-binary-0123456789abcdef")
	if err := os.WriteFile(filepath.Join(modelDir, "u2netp.onnx"), modelBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := fonts.NewRegistry()
	if _, err := reg.AddDir(fontDir); err != nil {
		t.Fatal(err)
	}
	srv := New("127.0.0.1:43123", token, reg, nil)
	srv.ICC = icc.NewRegistry(iccDir)
	srv.Assets = assets.NewRegistry(filepath.Join(base, "assets.json"))
	if _, err := srv.Assets.AddDir(assetDir); err != nil {
		t.Fatal(err)
	}
	srv.Models = models.NewManager(modelDir)
	srv.Workspace = workspace.NewManager(filepath.Join(base, "ws.json"))
	root, err := srv.Workspace.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	h := srv.Handler()

	// Find seeded refs
	var fontRef string
	for _, f := range reg.List() {
		if f.Family == "StreamTestFont" {
			fontRef = f.FontRef
			break
		}
	}
	if fontRef == "" {
		t.Fatal("failed to locate seeded StreamTestFont")
	}

	var iccRef string
	for _, p := range srv.ICC.List() {
		if p.Name == "StreamTestRGB" {
			iccRef = p.ProfileRef
			break
		}
	}
	if iccRef == "" {
		t.Fatal("failed to locate seeded StreamTestRGB ICC profile")
	}

	assetRef := srv.Assets.List("all")[0].AssetRef

	// 1. Streaming PUT /workspace/file + GET + HEAD + Range
	wsPayload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ-streamed-psd")
	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:43123/workspace/file?rootId="+root.RootID+"&relPath=stream.psd&kind=manual&label=s1", bytes.NewReader(wsPayload))
	putReq.Header.Set("Origin", "https://photodew.com")
	putReq.Header.Set("X-PhotoDew-Token", token)
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/file failed: %d %s", putRec.Code, putRec.Body.String())
	}
	var putResp struct {
		OK   bool `json:"ok"`
		File struct {
			VersionCount int `json:"versionCount"`
		} `json:"file"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &putResp); err != nil || !putResp.OK || putResp.File.VersionCount != 1 {
		t.Fatalf("unexpected PUT /workspace/file response: %s", putRec.Body.String())
	}

	// GET /workspace/file -> streaming + B2 security headers
	getWS := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/workspace/file?rootId="+root.RootID+"&relPath=stream.psd", nil)
	getWS.Header.Set("Origin", "https://photodew.com")
	getWS.Header.Set("X-PhotoDew-Token", token)
	recWS := httptest.NewRecorder()
	h.ServeHTTP(recWS, getWS)
	if recWS.Code != http.StatusOK || !bytes.Equal(recWS.Body.Bytes(), wsPayload) {
		t.Fatalf("GET /workspace/file mismatch: code=%d len=%d", recWS.Code, recWS.Body.Len())
	}
	assertBinarySecurityHeaders(t, "GET /workspace/file", recWS.Header())
	if got := recWS.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("GET /workspace/file Content-Type=%q, want application/octet-stream", got)
	}

	// HEAD /workspace/file -> 200 with empty body and security headers
	headWS := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:43123/workspace/file?rootId="+root.RootID+"&relPath=stream.psd", nil)
	headWS.Header.Set("Origin", "https://photodew.com")
	headWS.Header.Set("X-PhotoDew-Token", token)
	recHeadWS := httptest.NewRecorder()
	h.ServeHTTP(recHeadWS, headWS)
	if recHeadWS.Code != http.StatusOK || recHeadWS.Body.Len() != 0 {
		t.Fatalf("HEAD /workspace/file failed: code=%d bodyLen=%d", recHeadWS.Code, recHeadWS.Body.Len())
	}
	assertBinarySecurityHeaders(t, "HEAD /workspace/file", recHeadWS.Header())

	// Range GET /workspace/file -> 206 Partial Content
	rangeWS := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/workspace/file?rootId="+root.RootID+"&relPath=stream.psd", nil)
	rangeWS.Header.Set("Origin", "https://photodew.com")
	rangeWS.Header.Set("X-PhotoDew-Token", token)
	rangeWS.Header.Set("Range", "bytes=0-9")
	recRangeWS := httptest.NewRecorder()
	h.ServeHTTP(recRangeWS, rangeWS)
	if recRangeWS.Code != http.StatusPartialContent || recRangeWS.Body.String() != "0123456789" {
		t.Fatalf("Range GET /workspace/file failed: code=%d body=%q", recRangeWS.Code, recRangeWS.Body.String())
	}
	assertBinarySecurityHeaders(t, "Range GET /workspace/file", recRangeWS.Header())

	// 2. Streaming /fonts/<ref>: GET, HEAD, Range, X-Font-SHA256, B2 security headers
	getFont := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/fonts/"+fontRef, nil)
	getFont.Header.Set("Origin", "https://photodew.com")
	recFont := httptest.NewRecorder()
	h.ServeHTTP(recFont, getFont)
	if recFont.Code != http.StatusOK || !bytes.Equal(recFont.Body.Bytes(), fontBytes) {
		t.Fatalf("GET /fonts/%s failed: code=%d len=%d", fontRef, recFont.Code, recFont.Body.Len())
	}
	assertBinarySecurityHeaders(t, "GET /fonts", recFont.Header())
	if got := recFont.Header().Get("X-Font-SHA256"); got != wantFontSHA {
		t.Fatalf("GET /fonts X-Font-SHA256 = %q, want %q", got, wantFontSHA)
	}
	if got := recFont.Header().Get("Content-Type"); got != "font/woff2" {
		t.Fatalf("GET /fonts Content-Type = %q, want font/woff2", got)
	}

	headFont := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:43123/fonts/"+fontRef, nil)
	headFont.Header.Set("Origin", "https://photodew.com")
	recHeadFont := httptest.NewRecorder()
	h.ServeHTTP(recHeadFont, headFont)
	if recHeadFont.Code != http.StatusOK || recHeadFont.Body.Len() != 0 {
		t.Fatalf("HEAD /fonts failed: code=%d bodyLen=%d", recHeadFont.Code, recHeadFont.Body.Len())
	}
	if got := recHeadFont.Header().Get("X-Font-SHA256"); got != wantFontSHA {
		t.Fatalf("HEAD /fonts X-Font-SHA256 = %q, want %q", got, wantFontSHA)
	}

	rangeFont := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/fonts/"+fontRef, nil)
	rangeFont.Header.Set("Origin", "https://photodew.com")
	rangeFont.Header.Set("Range", "bytes=0-3")
	recRangeFont := httptest.NewRecorder()
	h.ServeHTTP(recRangeFont, rangeFont)
	if recRangeFont.Code != http.StatusPartialContent || recRangeFont.Body.String() != "wOF2" {
		t.Fatalf("Range GET /fonts failed: code=%d body=%q", recRangeFont.Code, recRangeFont.Body.String())
	}

	// 3. Streaming /icc/<ref>: GET, HEAD, Range, B2 security headers
	getICC := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/icc/"+iccRef, nil)
	getICC.Header.Set("Origin", "https://photodew.com")
	recICC := httptest.NewRecorder()
	h.ServeHTTP(recICC, getICC)
	if recICC.Code != http.StatusOK || !bytes.Equal(recICC.Body.Bytes(), iccBytes) {
		t.Fatalf("GET /icc/%s failed: code=%d", iccRef, recICC.Code)
	}
	assertBinarySecurityHeaders(t, "GET /icc", recICC.Header())

	rangeICC := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/icc/"+iccRef, nil)
	rangeICC.Header.Set("Origin", "https://photodew.com")
	rangeICC.Header.Set("Range", "bytes=36-39")
	recRangeICC := httptest.NewRecorder()
	h.ServeHTTP(recRangeICC, rangeICC)
	if recRangeICC.Code != http.StatusPartialContent || recRangeICC.Body.String() != "acsp" {
		t.Fatalf("Range GET /icc failed: code=%d body=%q", recRangeICC.Code, recRangeICC.Body.String())
	}

	// 4. Streaming /assets/<ref>: auth required, GET, HEAD, Range, B2 security headers
	rangeAsset := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/"+assetRef, nil)
	rangeAsset.Header.Set("Origin", "https://photodew.com")
	rangeAsset.Header.Set("X-PhotoDew-Token", token)
	rangeAsset.Header.Set("Range", "bytes=0-3")
	recRangeAsset := httptest.NewRecorder()
	h.ServeHTTP(recRangeAsset, rangeAsset)
	if recRangeAsset.Code != http.StatusPartialContent || recRangeAsset.Body.String() != "<svg" {
		t.Fatalf("Range GET /assets failed: code=%d body=%q", recRangeAsset.Code, recRangeAsset.Body.String())
	}
	assertBinarySecurityHeaders(t, "Range GET /assets", recRangeAsset.Header())

	// 5. Streaming /models/<id>: GET, HEAD, Range, B2 security headers
	rangeModel := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/models/u2netp", nil)
	rangeModel.Header.Set("Origin", "https://photodew.com")
	rangeModel.Header.Set("Range", "bytes=0-8")
	recRangeModel := httptest.NewRecorder()
	h.ServeHTTP(recRangeModel, rangeModel)
	if recRangeModel.Code != http.StatusPartialContent || recRangeModel.Body.String() != "mock-onnx" {
		t.Fatalf("Range GET /models/u2netp failed: code=%d body=%q", recRangeModel.Code, recRangeModel.Body.String())
	}
	assertBinarySecurityHeaders(t, "Range GET /models", recRangeModel.Header())

	headModel := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:43123/models/u2netp", nil)
	headModel.Header.Set("Origin", "https://photodew.com")
	recHeadModel := httptest.NewRecorder()
	h.ServeHTTP(recHeadModel, headModel)
	if recHeadModel.Code != http.StatusOK || recHeadModel.Body.Len() != 0 {
		t.Fatalf("HEAD /models/u2netp failed: code=%d bodyLen=%d", recHeadModel.Code, recHeadModel.Body.Len())
	}
	assertBinarySecurityHeaders(t, "HEAD /models", recHeadModel.Header())

	// 6. Symlink rejection on streaming binary routes (/assets/ and /models/)
	outsideSecret := filepath.Join(t.TempDir(), "secret.svg")
	if err := os.WriteFile(outsideSecret, []byte("<svg>SECRET</svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	assetSym := filepath.Join(assetDir, "escape.svg")
	if err := os.Symlink(outsideSecret, assetSym); err == nil {
		srv.Assets.Refresh()
		for _, a := range srv.Assets.List("all") {
			if a.Name == "escape.svg" {
				reqSym := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/"+a.AssetRef, nil)
				reqSym.Header.Set("Origin", "https://photodew.com")
				reqSym.Header.Set("X-PhotoDew-Token", token)
				recSym := httptest.NewRecorder()
				h.ServeHTTP(recSym, reqSym)
				assertStructuredHTTPError(t, "symlink /assets", recSym, http.StatusNotFound)
			}
		}
	}
	modelSym := filepath.Join(modelDir, "silueta.onnx")
	if err := os.Symlink(outsideSecret, modelSym); err == nil {
		reqModelSym := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/models/silueta", nil)
		reqModelSym.Header.Set("Origin", "https://photodew.com")
		recModelSym := httptest.NewRecorder()
		h.ServeHTTP(recModelSym, reqModelSym)
		assertStructuredHTTPError(t, "symlink /models", recModelSym, http.StatusNotFound)
	}
}
