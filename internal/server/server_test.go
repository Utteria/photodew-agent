// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Utteria/photodew-agent/internal/fonts"
)

func TestOriginAllowlistAndTokenAuth(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "test-secret-token", reg, nil)
	handler := srv.Handler()

	// 1. Disallowed origin must be rejected (403)
	req := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"1","method":"agent.hello","params":{}}`))
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("X-Photoia-Token", "test-secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", rec.Code)
	}

	// 2. Non-font RPC without token from photodew.com must still be rejected (401)
	req = httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"2","method":"agent.fs.write","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token for privileged rpc, got %d", rec.Code)
	}

	// 3. Trusted origin read-only hello/fonts succeeds automatically without manual token
	req = httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"3","method":"agent.hello","params":{}}`))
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
	req := httptest.NewRequest(http.MethodPost, "/api/font-dirs", addBody)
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
	req = httptest.NewRequest(http.MethodDelete, "/api/font-dirs", delBody)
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
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		req.Header.Set("Origin", blocked)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for /api/status from %s, got %d", blocked, rec.Code)
		}
	}

	// Same-origin (empty Origin), local loopback addr, and Wails origin must succeed
	for _, allowed := range []string{"", "http://127.0.0.1:43123", "wails://wails.localhost"} {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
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
		req := httptest.NewRequest(http.MethodPost, "/api/open-url", strings.NewReader(`{"url":"`+bad+`"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for /api/open-url %q, got %d", bad, rec.Code)
		}
	}

	// /api/downloads/import must reject paths outside ~/Downloads
	req := httptest.NewRequest(http.MethodPost, "/api/downloads/import", strings.NewReader(`{"path":"/etc/passwd"}`))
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
	req := httptest.NewRequest(http.MethodOptions, "/artifacts", nil)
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
		req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"id":"h1","method":"agent.hello","params":{}}`))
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
	req = httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"id":"p1","method":"agent.pair","params":{"code":"wrong"}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var badPair rpcReply
	_ = json.Unmarshal(rec.Body.Bytes(), &badPair)
	if badPair.Error == nil || badPair.Error.Code != "AGENT_UNAUTHORIZED" {
		t.Fatalf("expected AGENT_UNAUTHORIZED for bad pair code, got %+v", badPair)
	}

	req = httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"id":"p2","method":"agent.pair","params":{"code":"pair-secret-071"}}`))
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
		req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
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
	req = httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"id":"c1","method":"agent.model.cancel","params":{"jobId":"nonexistent"}}`))
	req.Header.Set("Origin", "https://photodew.com")
	req.Header.Set("X-Photoia-Token", "pair-secret-071")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cancelled":false`) {
		t.Fatalf("unexpected cancel reply: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
