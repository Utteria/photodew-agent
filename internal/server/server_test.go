// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/workspace"
)

func loopbackReq(method, path string, body *bytes.Buffer) *http.Request {
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, "http://127.0.0.1:43123"+path, body)
	} else {
		req = httptest.NewRequest(method, "http://127.0.0.1:43123"+path, nil)
	}
	return req
}

func TestOriginAllowlistAndTokenAuth(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "test-secret-token", reg, nil)
	handler := srv.Handler()

	// 1. Disallowed origin must be rejected (403)
	req := loopbackReq(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"1","method":"agent.hello","params":{}}`))
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("X-Photoia-Token", "test-secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", rec.Code)
	}

	// 2. Non-font RPC without token from photodew.com must still be rejected (401)
	req = loopbackReq(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"2","method":"agent.fs.write","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token for privileged rpc, got %d", rec.Code)
	}

	// 3. Trusted origin read-only hello/fonts succeeds automatically without manual token
	req = loopbackReq(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"3","method":"agent.hello","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for trusted origin hello, got %d", rec.Code)
	}
	var reply rpcReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", reply.Error)
	}
}

func TestCustomFontDirAddAndRemove(t *testing.T) {
	tmpDir := t.TempDir()
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "test-token", reg, nil)
	h := srv.Handler()

	// Add custom directory
	addBody := strings.NewReader(`{"path":` + `"` + strings.ReplaceAll(tmpDir, `\`, `\\`) + `"}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/api/font-dirs", addBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 adding custom dir, got %d: %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, d := range reg.CustomDirs() {
		if d == tmpDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected %s in custom dirs, got %v", tmpDir, reg.CustomDirs())
	}

	// Remove custom directory
	delBody := strings.NewReader(`{"path":` + `"` + strings.ReplaceAll(tmpDir, `\`, `\\`) + `"}`)
	req = httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:43123/api/font-dirs", delBody)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 removing custom dir, got %d", rec.Code)
	}
	for _, d := range reg.CustomDirs() {
		if d == tmpDir {
			t.Fatalf("expected %s removed from custom dirs", tmpDir)
		}
	}
}

func TestLocalDashboardAPIIsolation(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "secret-token-xyz", reg, nil)
	h := srv.Handler()

	// External origin (even photodew.com) must NOT read local dashboard /api/status (which exposes token)
	for _, blocked := range []string{"https://photodew.com", "https://evil.example.com", "http://localhost:3000"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/api/status", nil)
		req.Header.Set("Origin", blocked)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for /api/status from %s, got %d", blocked, rec.Code)
		}
	}

	// Same-origin (empty Origin), local loopback addr, and Wails origin must succeed
	for _, allowed := range []string{"", "http://127.0.0.1:43123", "wails://wails.localhost"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/api/status", nil)
		if allowed != "" {
			req.Header.Set("Origin", allowed)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for /api/status from %q, got %d", allowed, rec.Code)
		}
	}

	// /api/open-url must reject non-https URLs
	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://example.com"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/api/open-url", strings.NewReader(`{"url":"`+bad+`"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for /api/open-url %q, got %d", bad, rec.Code)
		}
	}

	// /api/downloads/import must reject paths outside ~/Downloads
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/api/downloads/import", strings.NewReader(`{"path":"/etc/passwd"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for path outside Downloads, got %d", rec.Code)
	}
}

func TestWebIntegrationContractsV071(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "pair-secret-071", reg, nil)
	h := srv.Handler()

	// 1. CORS OPTIONS preflight on /artifacts must allow all 5 Web headers
	req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:43123/artifacts", nil)
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "Content-Type, Authorization, X-Photoia-Token, X-Photoia-Width, X-Photoia-Height")
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for OPTIONS /artifacts, got %d", rec.Code)
	}
	allowHeaders := rec.Header().Get("Access-Control-Allow-Headers")
	for _, want := range []string{"Content-Type", "Authorization", "X-Photoia-Token", "X-Photoia-Width", "X-Photoia-Height"} {
		if !strings.Contains(allowHeaders, want) {
			t.Fatalf("Access-Control-Allow-Headers missing %q: %q", want, allowHeaders)
		}
	}
	if rec.Header().Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("expected Access-Control-Allow-Private-Network: true")
	}

	// 2. agent.hello reports paired=false without token and paired=true with token
	callHello := func(tokenHeader string) bool {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"h1","method":"agent.hello","params":{}}`))
		req.Header.Set("Origin", "https://photodew.com")
		if tokenHeader != "" {
			req.Header.Set("Authorization", "Bearer "+tokenHeader)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("agent.hello status %d", rec.Code)
		}
		var out struct {
			Result struct {
				Paired bool `json:"paired"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode hello: %v", err)
		}
		return out.Result.Paired
	}
	if callHello("") {
		t.Fatal("expected paired=false when calling agent.hello without token")
	}
	if !callHello("pair-secret-071") {
		t.Fatal("expected paired=true when calling agent.hello with valid token")
	}

	// 3. agent.pair exchanges valid code for token, rejects wrong code
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"p1","method":"agent.pair","params":{"code":"wrong"}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var badPair rpcReply
	_ = json.Unmarshal(rec.Body.Bytes(), &badPair)
	if badPair.Error == nil || badPair.Error.Code != "AGENT_UNAUTHORIZED" {
		t.Fatalf("expected AGENT_UNAUTHORIZED for bad pair code, got %+v", badPair)
	}

	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"p2","method":"agent.pair","params":{"code":"pair-secret-071"}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var okPair struct {
		Result struct {
			Token string `json:"token"`
		} `json:"result"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &okPair)
	if okPair.Result.Token != "pair-secret-071" {
		t.Fatalf("expected token from agent.pair, got %q", okPair.Result.Token)
	}

	// 4. GET /events accepts Authorization: Bearer and X-Photoia-Token headers
	for _, hdr := range [][2]string{
		{"Authorization", "Bearer pair-secret-071"},
		{"X-Photoia-Token", "pair-secret-071"},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/events", nil).WithContext(ctx)
		req.Header.Set("Origin", "https://photodew.com")
		req.Header.Set(hdr[0], hdr[1])
		cancel() // immediately close after initial event: ready flush
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: ready") {
			t.Fatalf("GET /events with %s failed: code=%d body=%q", hdr[0], rec.Code, rec.Body.String())
		}
	}

	// 5. agent.model.cancel returns both cancelled and job object when job exists
	// Seed a completed/running job via StartInfer failure or CancelJob check:
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"c1","method":"agent.model.cancel","params":{"jobId":"nonexistent"}}`))
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("X-Photoia-Token", "pair-secret-071")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":false`) {
		t.Fatalf("unexpected cancel reply: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDNSRebindingHostCheck(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "secret-host-token", reg, nil)
	h := srv.Handler()

	// Malicious Host with empty Origin must be rejected with 403
	for _, badHost := range []string{"evil.com:43123", "127.0.0.1:9999", "localhost:9999", "127.0.0.1", "wails.localhost", "127.0.0.1.evil.com:43123"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+badHost+"/api/status", nil)
		req.Host = badHost
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for Host %q on /api/status, got %d", badHost, rec.Code)
		}
	}

	// Exact bound host and localhost:<port> must succeed
	for _, okHost := range []string{"127.0.0.1:43123", "localhost:43123"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+okHost+"/api/status", nil)
		req.Host = okHost
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for Host %q on /api/status, got %d", okHost, rec.Code)
		}
	}

	// IPv6 loopback binding accepts [::1]:<port> and localhost:<port>, rejects evil.com:<port>
	srv6 := New("[::1]:43123", "secret-v6", reg, nil)
	h6 := srv6.Handler()
	reqV6 := httptest.NewRequest(http.MethodGet, "http://[::1]:43123/api/status", nil)
	reqV6.Host = "[::1]:43123"
	recV6 := httptest.NewRecorder()
	h6.ServeHTTP(recV6, reqV6)
	if recV6.Code != http.StatusOK {
		t.Fatalf("expected 200 for IPv6 bound host, got %d", recV6.Code)
	}
	reqBadV6 := httptest.NewRequest(http.MethodGet, "http://evil.com:43123/api/status", nil)
	reqBadV6.Host = "evil.com:43123"
	recBadV6 := httptest.NewRecorder()
	h6.ServeHTTP(recBadV6, reqBadV6)
	if recBadV6.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for evil.com on IPv6 server, got %d", recBadV6.Code)
	}
}

func TestHTTPWailsAndDevOriginsRejectedByDefault(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "secret-origin-token", reg, nil)
	h := srv.Handler()

	// http://wails.localhost and http://wails.localhost:* must be rejected from local GUI API
	for _, badOrigin := range []string{"http://wails.localhost", "http://wails.localhost:34115"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/api/status", nil)
		req.Header.Set("Origin", badOrigin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for /api/status from %q, got %d", badOrigin, rec.Code)
		}
	}

	// Default production AllowedOrigins must reject http://localhost:* and http://127.0.0.1:* on other ports
	for _, devOrigin := range []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"1","method":"agent.hello","params":{}}`))
		req.Header.Set("Origin", devOrigin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for dev origin %q by default, got %d", devOrigin, rec.Code)
		}
	}

	// Exact same-origin local GUI font preview (Origin: http://127.0.0.1:43123) must not be 403
	reqSameFont := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/fonts/f_nonexistent", nil)
	reqSameFont.Header.Set("Origin", "http://127.0.0.1:43123")
	recSameFont := httptest.NewRecorder()
	h.ServeHTTP(recSameFont, reqSameFont)
	if recSameFont.Code != http.StatusNotFound {
		t.Fatalf("expected exact same-origin /fonts/ to pass CORS (404 missing font, not 403), got %d", recSameFont.Code)
	}
	// Different loopback port on /fonts/ must still be rejected with 403
	reqOtherPortFont := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/fonts/f_nonexistent", nil)
	reqOtherPortFont.Header.Set("Origin", "http://127.0.0.1:5173")
	recOtherPortFont := httptest.NewRecorder()
	h.ServeHTTP(recOtherPortFont, reqOtherPortFont)
	if recOtherPortFont.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for different loopback port on /fonts/, got %d", recOtherPortFont.Code)
	}

	// Enabling dev origins (--allow-dev-origins) allows localhost/127.0.0.1 while keeping evil origins blocked
	srv.EnableDevOrigins()
	reqDev := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"2","method":"agent.hello","params":{}}`))
	reqDev.Header.Set("Origin", "http://localhost:5173")
	recDev := httptest.NewRecorder()
	h.ServeHTTP(recDev, reqDev)
	if recDev.Code != http.StatusOK {
		t.Fatalf("expected 200 for http://localhost:5173 after EnableDevOrigins, got %d", recDev.Code)
	}
	reqEvil := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"3","method":"agent.hello","params":{}}`))
	reqEvil.Header.Set("Origin", "https://evil.example.com")
	recEvil := httptest.NewRecorder()
	h.ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for evil origin even after EnableDevOrigins, got %d", recEvil.Code)
	}
}

func TestAssetSVGAuthHeadersAndBinaryMethods(t *testing.T) {
	assetDir := t.TempDir()
	svgPayload := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
	if err := os.WriteFile(filepath.Join(assetDir, "evil.svg"), []byte(svgPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "asset-secret-token", reg, nil)
	srv.Assets = assets.NewRegistry(filepath.Join(t.TempDir(), "assets.json"))
	if _, err := srv.Assets.AddDir(assetDir); err != nil {
		t.Fatalf("AddDir failed: %v", err)
	}
	list := srv.Assets.List("all")
	if len(list) == 0 {
		t.Fatal("expected seeded SVG asset")
	}
	ref := list[0].AssetRef
	h := srv.Handler()

	// 1. /assets/<ref> without token must return 401
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/"+ref, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /assets/%s, got %d", ref, rec.Code)
	}

	// 2. /assets/<ref> with valid token must set CSP sandbox, nosniff, Content-Disposition: attachment
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/assets/"+ref, nil)
	req.Header.Set("X-Photoia-Token", "asset-secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated /assets/%s, got %d", ref, rec.Code)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("expected CSP sandbox header, got %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("expected Content-Disposition: attachment, got %q", got)
	}

	// 2b. HEAD on /assets/<ref> with valid token succeeds with security headers and empty body
	reqHead := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:43123/assets/"+ref, nil)
	reqHead.Header.Set("X-Photoia-Token", "asset-secret-token")
	recHead := httptest.NewRecorder()
	h.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
		t.Fatalf("expected 200 with empty body for HEAD /assets/%s, got %d len=%d", ref, recHead.Code, recHead.Body.Len())
	}
	if got := recHead.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("expected CSP sandbox on HEAD /assets, got %q", got)
	}

	// 3. Non-GET/HEAD methods must be rejected (405) on binary routes
	for _, route := range []string{"/assets/" + ref, "/fonts/missing", "/icc/missing", "/models/u2netp"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			req := httptest.NewRequest(method, "http://127.0.0.1:43123"+route, nil)
			req.Header.Set("X-Photoia-Token", "asset-secret-token")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("expected 405 for %s %s, got %d", method, route, rec.Code)
			}
		}
	}
}

func TestUnpairRotatesTokenAndDisconnectsSSE(t *testing.T) {
	reg := fonts.NewRegistry()
	oldToken := "initial-pair-token-0123456789ab"
	srv := New("127.0.0.1:43123", oldToken, reg, nil)
	h := srv.Handler()

	// Start an active SSE client with oldToken
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseDone := make(chan struct{})
	sseReady := make(chan struct{})
	go func() {
		defer close(sseDone)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/events", nil).WithContext(sseCtx)
		req.Header.Set("Origin", "https://photodew.com")
		req.Header.Set("X-Photoia-Token", oldToken)
		rec := &notifyFlushRecorder{ResponseRecorder: httptest.NewRecorder(), onFlush: func() {
			select {
			case <-sseReady:
			default:
				close(sseReady)
			}
		}}
		h.ServeHTTP(rec, req)
	}()

	select {
	case <-sseReady:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE client did not become ready")
	}

	// Call agent.unpair with oldToken
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"u1","method":"agent.unpair","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("X-Photoia-Token", oldToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent.unpair expected 200, got %d", rec.Code)
	}

	// Active SSE client must disconnect promptly
	select {
	case <-sseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE client to disconnect after agent.unpair")
	}

	// Old token must immediately return 401 on privileged RPC
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"u2","method":"agent.workspace.roots","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("X-Photoia-Token", oldToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old token after agent.unpair, got %d", rec.Code)
	}
}

type notifyFlushRecorder struct {
	*httptest.ResponseRecorder
	onFlush func()
}

func (r *notifyFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	if r.onFlush != nil {
		r.onFlush()
	}
}

func TestDownloadsImportSymlinkEscapeRejected(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	downloadsDir := filepath.Join(fakeHome, "Downloads")
	outsideDir := t.TempDir()
	if err := os.MkdirAll(downloadsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.ttf")
	if err := os.WriteFile(outsideFile, []byte("not-a-font-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(downloadsDir, "escape.ttf")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatalf("symlink setup failed: %v", err)
	}

	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "dl-secret", reg, nil)
	h := srv.Handler()

	body, _ := json.Marshal(map[string]string{"path": linkPath})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/api/downloads/import", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for symlink escape out of Downloads, got %d: %s", rec.Code, rec.Body.String())
	}
}

var upperSnakeRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func assertStructuredHTTPError(t *testing.T, label string, rec *httptest.ResponseRecorder, wantStatus int) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("%s: expected HTTP %d, got %d (body=%q)", label, wantStatus, rec.Code, rec.Body.String())
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%s: expected Content-Type application/json; charset=utf-8, got %q (body=%q)", label, ct, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("%s: response is not valid JSON (%v): %q", label, err, rec.Body.String())
	}
	errRaw, ok := raw["error"]
	if !ok {
		t.Fatalf("%s: missing top-level error object in %q", label, rec.Body.String())
	}
	var env struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(errRaw, &env); err != nil {
		t.Fatalf("%s: error field must be structured object {code,message}, not string/other (%v): %q", label, err, rec.Body.String())
	}
	if !upperSnakeRe.MatchString(env.Code) {
		t.Fatalf("%s: error.code %q must be UPPER_SNAKE", label, env.Code)
	}
	if strings.TrimSpace(env.Message) == "" {
		t.Fatalf("%s: error.message must be non-empty", label)
	}
}

func TestStructuredHTTPErrorEnvelopes(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "err-envelope-token", reg, nil)
	srv.Workspace = workspace.NewManager(filepath.Join(t.TempDir(), "ws.json"))
	h := srv.Handler()

	type errCase struct {
		name       string
		method     string
		target     string
		host       string
		origin     string
		token      string
		body       string
		wantStatus int
	}

	cases := []errCase{
		// Host & Origin guards
		{name: "host-rejected", method: http.MethodGet, target: "/api/status", host: "evil.com:43123", wantStatus: http.StatusForbidden},
		{name: "api-origin-rejected", method: http.MethodGet, target: "/api/status", origin: "https://photodew.com", wantStatus: http.StatusForbidden},
		{name: "cors-origin-rejected", method: http.MethodGet, target: "/fonts/missing", origin: "https://evil.example.com", wantStatus: http.StatusForbidden},

		// /workspace/file
		{name: "ws-file-unauth", method: http.MethodGet, target: "/workspace/file?rootId=ws_x&relPath=a.psd", origin: "https://photodew.com", wantStatus: http.StatusUnauthorized},
		{name: "ws-file-method", method: http.MethodPost, target: "/workspace/file?rootId=ws_x&relPath=a.psd", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusMethodNotAllowed},
		{name: "ws-file-get-bad-root", method: http.MethodGet, target: "/workspace/file?rootId=ws_missing&relPath=a.psd", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusBadRequest},
		{name: "ws-file-put-bad-root", method: http.MethodPut, target: "/workspace/file?rootId=ws_missing&relPath=a.psd", origin: "https://photodew.com", token: "err-envelope-token", body: "abc", wantStatus: http.StatusBadRequest},

		// /artifacts and /artifacts/<id>
		{name: "artifacts-unauth", method: http.MethodPost, target: "/artifacts", origin: "https://photodew.com", wantStatus: http.StatusUnauthorized},
		{name: "artifacts-method", method: http.MethodGet, target: "/artifacts", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusMethodNotAllowed},
		{name: "artifacts-bad-dims", method: http.MethodPost, target: "/artifacts", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusBadRequest},
		{name: "artifacts-get-unauth", method: http.MethodGet, target: "/artifacts/art_missing", origin: "https://photodew.com", wantStatus: http.StatusUnauthorized},
		{name: "artifacts-get-method", method: http.MethodPost, target: "/artifacts/art_missing", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusMethodNotAllowed},
		{name: "artifacts-get-404", method: http.MethodGet, target: "/artifacts/art_missing", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusNotFound},

		// /api/*
		{name: "api-font-dirs-bad-json", method: http.MethodPost, target: "/api/font-dirs", body: "{bad", wantStatus: http.StatusBadRequest},
		{name: "api-font-dirs-method", method: http.MethodPut, target: "/api/font-dirs", wantStatus: http.StatusMethodNotAllowed},
		{name: "api-font-dirs-pick-unavail", method: http.MethodPost, target: "/api/font-dirs/pick", wantStatus: http.StatusNotImplemented},
		{name: "api-open-url-non-https", method: http.MethodPost, target: "/api/open-url", body: `{"url":"http://example.com"}`, wantStatus: http.StatusBadRequest},
		{name: "api-downloads-import-forbidden", method: http.MethodPost, target: "/api/downloads/import", body: `{"path":"/etc/passwd"}`, wantStatus: http.StatusForbidden},
		{name: "api-ws-files-bad-root", method: http.MethodGet, target: "/api/workspace/files?rootId=ws_missing", wantStatus: http.StatusBadRequest},
		{name: "api-models-dl-unknown", method: http.MethodPost, target: "/api/models/download", body: `{"modelId":"nope"}`, wantStatus: http.StatusBadRequest},

		// Binary routes: /fonts/, /icc/, /assets/, /models/
		{name: "fonts-404", method: http.MethodGet, target: "/fonts/f_missing", origin: "https://photodew.com", wantStatus: http.StatusNotFound},
		{name: "fonts-405", method: http.MethodPost, target: "/fonts/f_missing", origin: "https://photodew.com", wantStatus: http.StatusMethodNotAllowed},
		{name: "icc-404", method: http.MethodGet, target: "/icc/icc_missing", origin: "https://photodew.com", wantStatus: http.StatusNotFound},
		{name: "icc-405", method: http.MethodPost, target: "/icc/icc_missing", origin: "https://photodew.com", wantStatus: http.StatusMethodNotAllowed},
		{name: "assets-401", method: http.MethodGet, target: "/assets/ast_missing", origin: "https://photodew.com", wantStatus: http.StatusUnauthorized},
		{name: "assets-404", method: http.MethodGet, target: "/assets/ast_missing", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusNotFound},
		{name: "assets-405", method: http.MethodPost, target: "/assets/ast_missing", origin: "https://photodew.com", token: "err-envelope-token", wantStatus: http.StatusMethodNotAllowed},
		{name: "models-404", method: http.MethodGet, target: "/models/unknown_model", origin: "https://photodew.com", wantStatus: http.StatusNotFound},
		{name: "models-405", method: http.MethodPost, target: "/models/unknown_model", origin: "https://photodew.com", wantStatus: http.StatusMethodNotAllowed},

		// /events
		{name: "events-401", method: http.MethodGet, target: "/events", origin: "https://photodew.com", wantStatus: http.StatusUnauthorized},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader *bytes.Reader
			if tc.body != "" {
				bodyReader = bytes.NewReader([]byte(tc.body))
			} else {
				bodyReader = bytes.NewReader(nil)
			}
			req := httptest.NewRequest(tc.method, "http://127.0.0.1:43123"+tc.target, bodyReader)
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.token != "" {
				req.Header.Set("X-PhotoDew-Token", tc.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assertStructuredHTTPError(t, tc.name, rec, tc.wantStatus)
		})
	}
}

func TestWorkspaceListVersionCountAndSingleIndexRead(t *testing.T) {
	wsDir := t.TempDir()
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "ws-list-token", reg, nil)
	srv.Workspace = workspace.NewManager(filepath.Join(t.TempDir(), "workspaces.json"))
	root, err := srv.Workspace.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// Create 12 files: 8 versioned (1..3 versions each) and 4 unversioned pre-existing files
	wantCounts := map[string]int{}
	for i := 0; i < 8; i++ {
		rel := fmt.Sprintf("doc_%02d.psd", i)
		versions := (i % 3) + 1
		for v := 0; v < versions; v++ {
			if _, _, err := srv.Workspace.WriteFileVersioned(root.RootID, rel, []byte(fmt.Sprintf("f%d-v%d", i, v)), "manual", "rev"); err != nil {
				t.Fatal(err)
			}
		}
		wantCounts[rel] = versions
	}
	for i := 0; i < 4; i++ {
		rel := fmt.Sprintf("raw_%02d.png", i)
		if err := os.WriteFile(filepath.Join(wsDir, rel), []byte("raw-png"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantCounts[rel] = 0
	}

	type historyReadCounter interface {
		HistoryIndexReadCount() int64
	}
	counter, hasCounter := any(srv.Workspace).(historyReadCounter)
	if !hasCounter {
		t.Fatal("expected workspace.Manager to expose HistoryIndexReadCount() for single-read verification")
	}

	h := srv.Handler()

	// 1. JSON-RPC agent.workspace.list must populate versionCount on every entry using a single index.json read
	beforeRPC := counter.HistoryIndexReadCount()
	rpcBody := fmt.Sprintf(`{"id":"ws-list-1","method":"agent.workspace.list","params":{"rootId":%q}}`, root.RootID)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(rpcBody))
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("Authorization", "Bearer ws-list-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	readsRPC := counter.HistoryIndexReadCount() - beforeRPC

	if rec.Code != http.StatusOK {
		t.Fatalf("agent.workspace.list failed: %d %s", rec.Code, rec.Body.String())
	}
	if readsRPC != 1 {
		t.Fatalf("expected agent.workspace.list to read index.json once for 12 files, got %d reads", readsRPC)
	}
	var rpcResp struct {
		Result struct {
			Files []map[string]any `json:"files"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("decode agent.workspace.list: %v", err)
	}
	if len(rpcResp.Result.Files) != len(wantCounts) {
		t.Fatalf("expected %d files, got %d", len(wantCounts), len(rpcResp.Result.Files))
	}
	for _, f := range rpcResp.Result.Files {
		rel, _ := f["relPath"].(string)
		vcRaw, present := f["versionCount"]
		if !present {
			t.Fatalf("agent.workspace.list entry %q missing versionCount field: %+v", rel, f)
		}
		gotVC := int(vcRaw.(float64))
		if gotVC != wantCounts[rel] {
			t.Fatalf("agent.workspace.list entry %q versionCount=%d, want %d", rel, gotVC, wantCounts[rel])
		}
	}

	// 2. Local GUI /api/workspace/files must also use single-read VersionCounts (1 read, not 12)
	beforeAPI := counter.HistoryIndexReadCount()
	reqAPI := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43123/api/workspace/files?rootId="+root.RootID, nil)
	recAPI := httptest.NewRecorder()
	h.ServeHTTP(recAPI, reqAPI)
	readsAPI := counter.HistoryIndexReadCount() - beforeAPI

	if recAPI.Code != http.StatusOK {
		t.Fatalf("/api/workspace/files failed: %d %s", recAPI.Code, recAPI.Body.String())
	}
	if readsAPI != 1 {
		t.Fatalf("expected /api/workspace/files to read index.json once for 12 files, got %d reads", readsAPI)
	}
}

func TestAssetsRPCRequiresAuthFaultInjection(t *testing.T) {
	assetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(assetDir, "grade.cube"), []byte("LUT_3D_SIZE 17\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "assets-auth-secret", reg, nil)
	srv.Assets = assets.NewRegistry(filepath.Join(t.TempDir(), "assets.json"))
	if _, err := srv.Assets.AddDir(assetDir); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Fault injection: unauthenticated agent.assets.list & agent.assets.refresh MUST fail with 401 AGENT_UNAUTHORIZED
	for _, method := range []string{"agent.assets.list", "agent.assets.refresh"} {
		body := fmt.Sprintf(`{"id":"unauth-%s","method":%q,"params":{}}`, method, method)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(body))
		req.Header.Set("Origin", "https://photodew.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d (body=%s)", method, rec.Code, rec.Body.String())
		}
		var reply rpcReply
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("decode 401 reply for %s: %v", method, err)
		}
		if reply.Error == nil || reply.Error.Code != "AGENT_UNAUTHORIZED" {
			t.Fatalf("expected AGENT_UNAUTHORIZED for %s, got %+v", method, reply)
		}
	}

	// Authenticated calls with Authorization: Bearer, X-PhotoDew-Token, and X-Photoia-Token MUST succeed
	authHeaders := [][2]string{
		{"Authorization", "Bearer assets-auth-secret"},
		{"X-PhotoDew-Token", "assets-auth-secret"},
		{"X-Photoia-Token", "assets-auth-secret"},
	}
	for _, hdr := range authHeaders {
		for _, method := range []string{"agent.assets.list", "agent.assets.refresh"} {
			body := fmt.Sprintf(`{"id":"auth-%s","method":%q,"params":{}}`, method, method)
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(body))
			req.Header.Set("Origin", "https://photodew.com")
			req.Header.Set(hdr[0], hdr[1])
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for authenticated %s via %s, got %d (%s)", method, hdr[0], rec.Code, rec.Body.String())
			}
			var resp struct {
				Result struct {
					Assets []map[string]any `json:"assets"`
				} `json:"result"`
				Error *rpcError `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode %s: %v", method, err)
			}
			if resp.Error != nil || len(resp.Result.Assets) != 1 {
				t.Fatalf("expected 1 asset for %s via %s, got err=%+v assets=%+v", method, hdr[0], resp.Error, resp.Result.Assets)
			}
		}
	}
}
