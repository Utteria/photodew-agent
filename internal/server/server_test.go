// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/fonts"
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

	// Default production AllowedOrigins must reject http://localhost:* and http://127.0.0.1:*
	for _, devOrigin := range []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:43123/rpc", strings.NewReader(`{"id":"1","method":"agent.hello","params":{}}`))
		req.Header.Set("Origin", devOrigin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for dev origin %q by default, got %d", devOrigin, rec.Code)
		}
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
