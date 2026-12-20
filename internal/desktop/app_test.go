// SPDX-License-Identifier: MIT
package desktop

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/server"
)

func TestWrapDesktopAPIHandlerWailsOriginsAndFaultInjection(t *testing.T) {
	const endpoint = "127.0.0.1:43123"
	reg := fonts.NewRegistry()
	srv := server.New(endpoint, "desktop-test-token", reg, nil)
	rawHandler := srv.Handler()
	wrapped := wrapDesktopAPIHandler(endpoint, rawHandler)

	// (a)-(c) Valid Wails production WebView Host + Origin pairs must succeed for both GET and write POST
	allowedCases := []struct {
		name   string
		host   string
		origin string
	}{
		{"macOS/Linux wails", "wails", "wails://wails"},
		{"macOS/Linux wails with port", "wails:34115", "wails://wails:34115"},
		{"macOS/Linux uppercase WAILS", "WAILS", "wails://wails"},
		{"Windows WebView2 http://wails.localhost", "wails.localhost", "http://wails.localhost"},
		{"Windows WebView2 http://wails.localhost with port", "wails.localhost:34115", "http://wails.localhost:34115"},
		{"Wails private scheme wails://wails.localhost", "wails.localhost", "wails://wails.localhost"},
		{"Wails private scheme wails://wails.localhost with port", "wails.localhost:34115", "wails://wails.localhost:34115"},
		{"Same-origin GET empty Origin on wails", "wails", ""},
		{"Same-origin GET empty Origin on wails.localhost", "wails.localhost", ""},
	}
	for _, tc := range allowedCases {
		// GET /api/status
		reqGet := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/status", nil)
		reqGet.Host = tc.host
		if tc.origin != "" {
			reqGet.Header.Set("Origin", tc.origin)
		}
		recGet := httptest.NewRecorder()
		wrapped.ServeHTTP(recGet, reqGet)
		if recGet.Code != http.StatusOK {
			t.Errorf("[allowed GET %s] Host=%q Origin=%q: expected 200, got %d (%s)", tc.name, tc.host, tc.origin, recGet.Code, strings.TrimSpace(recGet.Body.String()))
		}

		// Write POST /api/locale
		reqPost := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/locale", strings.NewReader(`{"locale":"en"}`))
		reqPost.Host = tc.host
		reqPost.Header.Set("Content-Type", "application/json")
		if tc.origin != "" {
			reqPost.Header.Set("Origin", tc.origin)
		}
		recPost := httptest.NewRecorder()
		wrapped.ServeHTTP(recPost, reqPost)
		if recPost.Code != http.StatusOK {
			t.Errorf("[allowed POST %s] Host=%q Origin=%q: expected 200, got %d (%s)", tc.name, tc.host, tc.origin, recPost.Code, strings.TrimSpace(recPost.Body.String()))
		}
	}

	// (d) Fault-injection via shim: untrusted hosts & origins must be rejected with 403
	shimBlockedCases := []struct {
		name   string
		host   string
		origin string
	}{
		{"evil host empty origin", "evil.com", ""},
		{"evil host with wails origin", "evil.com", "http://wails.localhost"},
		{"subdomain suffix spoof host", "wails.localhost.evil.com", ""},
		{"wails prefix spoof host", "wails.evil.com", "wails://wails"},
		{"valid wails host with https evil origin", "wails.localhost", "https://evil.com"},
		{"valid wails host with spoofed wails.localhost.evil.com origin", "wails.localhost", "http://wails.localhost.evil.com"},
		{"valid wails host with spoofed wails.evil.com origin", "wails.localhost", "http://wails.evil.com"},
		{"valid wails host with http://wails origin (disallowed)", "wails", "http://wails"},
		{"valid wails host with origin containing path", "wails.localhost", "http://wails.localhost/evil"},
	}
	for _, tc := range shimBlockedCases {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			path := "/api/status"
			var body *strings.Reader
			if method == http.MethodPost {
				path = "/api/locale"
				body = strings.NewReader(`{"locale":"en"}`)
			}
			var req *http.Request
			if body != nil {
				req = httptest.NewRequest(method, "http://"+tc.host+path, body)
			} else {
				req = httptest.NewRequest(method, "http://"+tc.host+path, nil)
			}
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			wrapped.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("[shim fault %s %s] Host=%q Origin=%q: expected 403, got %d", method, tc.name, tc.host, tc.origin, rec.Code)
			}
		}
	}

	// (e) Fault-injection direct external TCP srv.Handler() (bypassing shim) MUST reject Wails hosts/origins with 403
	directBlockedCases := []struct {
		name   string
		host   string
		origin string
	}{
		{"direct Host: wails", "wails", ""},
		{"direct Host: wails.localhost", "wails.localhost", ""},
		{"direct Host: wails + Origin: wails://wails", "wails", "wails://wails"},
		{"direct Host: wails.localhost + Origin: http://wails.localhost", "wails.localhost", "http://wails.localhost"},
		{"direct loopback Host + Origin: http://wails.localhost", endpoint, "http://wails.localhost"},
		{"direct loopback Host + Origin: wails://wails", endpoint, "wails://wails"},
	}
	for _, tc := range directBlockedCases {
		req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/status", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		rec := httptest.NewRecorder()
		rawHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("[direct TCP fault %s] Host=%q Origin=%q: expected 403, got %d", tc.name, tc.host, tc.origin, rec.Code)
		}
	}
}
