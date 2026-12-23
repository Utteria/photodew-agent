// SPDX-License-Identifier: MIT
package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/catalog"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/i18n"
	"github.com/Utteria/photodew-agent/internal/icc"
	"github.com/Utteria/photodew-agent/internal/models"
	"github.com/Utteria/photodew-agent/internal/updater"
	"github.com/Utteria/photodew-agent/internal/workspace"
)

const (
	AgentVersion    = "0.7.5"
	ProtocolVersion = 1
)

type AuditEntry struct {
	Timestamp string `json:"timestamp"`
	Origin    string `json:"origin"`
	Method    string `json:"method"`
	Status    int    `json:"status"`
	Detail    string `json:"detail,omitempty"`
}

type Server struct {
	Addr           string
	Token          string
	AllowedOrigins []string
	Fonts          *fonts.Registry
	Catalog        *catalog.Manager
	ICC            *icc.Registry
	Assets         *assets.Registry
	Workspace      *workspace.Manager
	Models         *models.Manager
	Updater        *updater.Manager
	GuiFS          fs.FS
	PickDir        func() (string, error)
	OpenURL        func(url string)
	OnLocaleChange func(locale string)
	Locale         string

	mu           sync.RWMutex
	auditLog     []AuditEntry
	sseMu        sync.Mutex
	sseClients   map[chan []byte]struct{}
	streamMu     sync.Mutex
	fontPaths    map[string]string
	iccPaths     map[string]string
	assetPaths   map[string]string
	fontSHACache map[string]cachedFileSHA
}

type rpcRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	ID     string    `json:"id"`
	Result any       `json:"result,omitempty"`
	Error  *rpcError `json:"error,omitempty"`
}

func GenerateToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func DefaultAllowedOrigins() []string {
	return []string{
		"https://photodew.com",
		"https://www.photodew.com",
		"https://beta.photodew.com",
	}
}

func DevAllowedOrigins() []string {
	return []string{
		"http://localhost",
		"http://127.0.0.1",
	}
}

func (s *Server) EnableDevOrigins() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dev := range DevAllowedOrigins() {
		exists := false
		for _, cur := range s.AllowedOrigins {
			if cur == dev {
				exists = true
				break
			}
		}
		if !exists {
			s.AllowedOrigins = append(s.AllowedOrigins, dev)
		}
	}
}

func (s *Server) currentToken() string {
	s.mu.RLock()
	tok := s.Token
	s.mu.RUnlock()
	return tok
}

func constantTimeTokenEqual(a, b string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) disconnectAllSSE() {
	s.sseMu.Lock()
	for ch := range s.sseClients {
		delete(s.sseClients, ch)
		close(ch)
	}
	s.sseMu.Unlock()
}

func (s *Server) rotateTokenAndDisconnectSSE() string {
	newTok := GenerateToken()
	s.mu.Lock()
	s.Token = newTok
	s.mu.Unlock()
	s.disconnectAllSSE()
	return newTok
}

func New(addr, token string, reg *fonts.Registry, guiFS fs.FS) *Server {
	if token == "" {
		token = GenerateToken()
	}
	s := &Server{
		Addr:           addr,
		Token:          token,
		AllowedOrigins: DefaultAllowedOrigins(),
		Fonts:          reg,
		Catalog:        catalog.NewManager(catalog.DefaultMirrorBase),
		ICC:            icc.NewRegistry(),
		Assets:         assets.NewRegistry(""),
		Workspace:      workspace.NewManager(""),
		Models:         models.NewManager(""),
		Updater:        updater.NewManager(AgentVersion),
		GuiFS:          guiFS,
		auditLog:       make([]AuditEntry, 0, 100),
		sseClients:     make(map[chan []byte]struct{}),
	}
	s.Models.SetOnJobUpdate(s.broadcastJobEvent)
	return s
}

func (s *Server) broadcastJobEvent(job models.Job) {
	raw, err := json.Marshal(job)
	if err != nil {
		return
	}
	frame := []byte(fmt.Sprintf("event: job\ndata: %s\n\n", raw))
	s.sseMu.Lock()
	for ch := range s.sseClients {
		select {
		case ch <- frame:
		default:
		}
	}
	s.sseMu.Unlock()
}

func (s *Server) recordAudit(origin, method string, status int, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := AuditEntry{
		Timestamp: time.Now().Format("15:04:05"),
		Origin:    origin,
		Method:    method,
		Status:    status,
		Detail:    detail,
	}
	s.auditLog = append([]AuditEntry{entry}, s.auditLog...)
	if len(s.auditLog) > 100 {
		s.auditLog = s.auditLog[:100]
	}
}

func (s *Server) currentLocale() string {
	s.mu.RLock()
	loc := s.Locale
	s.mu.RUnlock()
	if loc == "" {
		return i18n.LocaleEN
	}
	return i18n.Normalize(loc)
}

func (s *Server) AuditLog() []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, len(s.auditLog))
	copy(out, s.auditLog)
	return out
}

func (s *Server) SetPickDir(fn func() (string, error)) {
	s.mu.Lock()
	s.PickDir = fn
	s.mu.Unlock()
}

func (s *Server) SetOpenURL(fn func(url string)) {
	s.mu.Lock()
	s.OpenURL = fn
	s.mu.Unlock()
}

func (s *Server) SetOnLocaleChange(fn func(locale string)) {
	s.mu.Lock()
	s.OnLocaleChange = fn
	s.mu.Unlock()
}

func (s *Server) isAllowedHost(reqHost string) bool {
	reqHost = strings.TrimSpace(reqHost)
	if reqHost == "" {
		return false
	}
	boundHost, boundPort, err := net.SplitHostPort(s.Addr)
	if err != nil || boundPort == "" {
		return false
	}
	host, port, err := net.SplitHostPort(reqHost)
	if err != nil || port != boundPort {
		return false
	}
	host = strings.ToLower(host)
	boundHost = strings.ToLower(boundHost)
	if host == boundHost {
		return true
	}
	if host == "localhost" {
		return true
	}
	if boundHost == "::1" && host == "::1" {
		return true
	}
	return false
}

func (s *Server) requireLoopbackHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAllowedHost(r.Host) {
			s.recordAudit(r.Header.Get("Origin"), r.Method+" "+r.URL.Path, http.StatusForbidden, "host rejected")
			writeHTTPError(w, http.StatusForbidden, "HOST_NOT_ALLOWED", "host not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isLocalGUIOrigin(origin string) bool {
	if origin == "" {
		return true // Same-origin / native WebView / CLI
	}
	if origin == "http://"+s.Addr {
		return true
	}
	// Wails v2 embedded asset server private-scheme origins
	if origin == "wails://wails.localhost" ||
		strings.HasPrefix(origin, "wails://wails.localhost:") {
		return true
	}
	return false
}

func (s *Server) applyLocalGUIOnly(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if !s.isLocalGUIOrigin(origin) {
		s.recordAudit(origin, r.Method+" "+r.URL.Path, http.StatusForbidden, "local dashboard api rejected external origin")
		writeHTTPError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "origin not allowed")
		return false
	}
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

func (s *Server) isOriginAllowed(origin string) bool {
	if origin == "" {
		return true // Same-origin / local UI / CLI calls
	}
	if s.Addr != "" && origin == "http://"+s.Addr {
		return true // Exact same-origin (e.g. local GUI FontFace CORS fetch to /fonts/<ref>)
	}
	s.mu.RLock()
	allowedOrigins := make([]string, len(s.AllowedOrigins))
	copy(allowedOrigins, s.AllowedOrigins)
	s.mu.RUnlock()
	for _, allowed := range allowedOrigins {
		if origin == allowed || strings.HasPrefix(origin, allowed+":") {
			return true
		}
	}
	return false
}

func (s *Server) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin != "" {
		if !s.isOriginAllowed(origin) {
			s.recordAudit(origin, r.Method+" "+r.URL.Path, http.StatusForbidden, "origin rejected")
			writeHTTPError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "origin not allowed")
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-PhotoDew-Token, X-PhotoDew-Width, X-PhotoDew-Height, X-Photoia-Token, X-Photoia-Width, X-Photoia-Height")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, OPTIONS")
		if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

func (s *Server) checkToken(r *http.Request) bool {
	expected := s.currentToken()
	if tok := r.Header.Get("X-PhotoDew-Token"); tok != "" {
		return constantTimeTokenEqual(tok, expected)
	}
	if tok := r.Header.Get("X-Photoia-Token"); tok != "" {
		return constantTimeTokenEqual(tok, expected)
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return constantTimeTokenEqual(strings.TrimPrefix(auth, "Bearer "), expected)
	}
	if q := r.URL.Query().Get("token"); q != "" {
		return constantTimeTokenEqual(q, expected)
	}
	return false
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Local Dashboard API (strictly restricted to local Agent GUI / same-origin).
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		s.mu.RLock()
		allowedOrigins := make([]string, len(s.AllowedOrigins))
		copy(allowedOrigins, s.AllowedOrigins)
		s.mu.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"agentVersion":    AgentVersion,
			"protocolVersion": ProtocolVersion,
			"locale":          s.currentLocale(),
			"endpoint":        "http://" + s.Addr,
			"token":           s.currentToken(),
			"fontCount":       len(s.Fonts.List()),
			"fontDirs":        s.Fonts.Dirs(),
			"customDirs":      s.Fonts.CustomDirs(),
			"iccCount":        len(s.ICC.List()),
			"assetCount":      len(s.Assets.List("all")),
			"workspaceCount":  len(s.Workspace.Roots()),
			"allowedOrigins":  allowedOrigins,
			"auditLog":        s.AuditLog(),
		})
	})

	mux.HandleFunc("/api/font-dirs", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{
				"customDirs": s.Fonts.CustomDirs(),
				"fontDirs":   s.Fonts.Dirs(),
			})
		case http.MethodPost:
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			count, err := s.Fonts.AddDir(body.Path)
			if err != nil {
				writeHTTPError(w, http.StatusBadRequest, "FONT_DIR_ERROR", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"customDirs": s.Fonts.CustomDirs(),
				"fontDirs":   s.Fonts.Dirs(),
				"fontCount":  count,
				"fonts":      s.Fonts.List(),
			})
		case http.MethodDelete:
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			count := s.Fonts.RemoveDir(body.Path)
			writeJSON(w, http.StatusOK, map[string]any{
				"customDirs": s.Fonts.CustomDirs(),
				"fontDirs":   s.Fonts.Dirs(),
				"fontCount":  count,
				"fonts":      s.Fonts.List(),
			})
		default:
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	})

	mux.HandleFunc("/api/font-dirs/pick", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		s.mu.RLock()
		pickDir := s.PickDir
		s.mu.RUnlock()
		if pickDir == nil {
			writeHTTPError(w, http.StatusNotImplemented, "PICKER_UNAVAILABLE", "native folder picker unavailable")
			return
		}
		dir, err := pickDir()
		if err != nil {
			writeHTTPError(w, http.StatusInternalServerError, "PICKER_ERROR", err.Error())
			return
		}
		if strings.TrimSpace(dir) == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"cancelled":  true,
				"customDirs": s.Fonts.CustomDirs(),
			})
			return
		}
		count, err := s.Fonts.AddDir(dir)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "FONT_DIR_ERROR", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cancelled":  false,
			"added":      dir,
			"customDirs": s.Fonts.CustomDirs(),
			"fontDirs":   s.Fonts.Dirs(),
			"fontCount":  count,
			"fonts":      s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/fonts", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method == http.MethodPost {
			s.Fonts.Refresh()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"fonts": s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/open-web", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		s.mu.RLock()
		openURL := s.OpenURL
		s.mu.RUnlock()
		if openURL != nil {
			openURL("https://photodew.com")
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/open-url", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		parsed, err := url.Parse(strings.TrimSpace(body.URL))
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_URL", "only https URLs are allowed")
			return
		}
		s.mu.RLock()
		openURL := s.OpenURL
		s.mu.RUnlock()
		if openURL != nil {
			openURL(parsed.String())
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": parsed.String()})
	})

	mux.HandleFunc("/api/fonts/import", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 520<<20)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_UPLOAD", "invalid multipart upload")
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_UPLOAD", "missing font file")
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 513<<20))
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "READ_ERROR", "failed to read uploaded file")
			return
		}
		res, err := s.Catalog.ImportFontBytes(header.Filename, data)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "FONT_IMPORT_ERROR", err.Error())
			return
		}
		fontCount := s.Fonts.Refresh()
		writeJSON(w, http.StatusOK, map[string]any{
			"imported":  res,
			"fontCount": fontCount,
			"fonts":     s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/downloads/recent", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		items := catalog.RecentDownloadedFonts("", 15*time.Minute)
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("/api/downloads/import", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			writeHTTPError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "cannot resolve home directory")
			return
		}
		downloadsDir := filepath.Clean(filepath.Join(home, "Downloads"))
		target := filepath.Clean(strings.TrimSpace(body.Path))
		realDownloads, err := filepath.EvalSymlinks(downloadsDir)
		if err != nil {
			writeHTTPError(w, http.StatusForbidden, "FORBIDDEN_PATH", "Downloads directory unavailable")
			return
		}
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil {
			writeHTTPError(w, http.StatusForbidden, "FORBIDDEN_PATH", "path must be inside Downloads directory")
			return
		}
		rel, relErr := filepath.Rel(realDownloads, realTarget)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			writeHTTPError(w, http.StatusForbidden, "FORBIDDEN_PATH", "path must be inside Downloads directory")
			return
		}
		res, err := s.Catalog.ImportLocalFile(realTarget)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "FONT_IMPORT_ERROR", err.Error())
			return
		}
		fontCount := s.Fonts.Refresh()
		writeJSON(w, http.StatusOK, map[string]any{
			"imported":  res,
			"fontCount": fontCount,
			"fonts":     s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/locale", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"locale": s.currentLocale()})
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			Locale string `json:"locale"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		norm := i18n.Normalize(body.Locale)
		s.mu.Lock()
		s.Locale = norm
		cb := s.OnLocaleChange
		s.mu.Unlock()
		if cb != nil {
			cb(norm)
		}
		writeJSON(w, http.StatusOK, map[string]any{"locale": norm})
	})

	mux.HandleFunc("/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		force := r.URL.Query().Get("force") == "1"
		st, err := s.Updater.Check(force)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":          rpcError{Code: "UPDATE_CHECK_FAILED", Message: err.Error()},
				"currentVersion": st.CurrentVersion,
				"state":          st.State,
			})
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		if err := s.Updater.Apply(); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "UPDATE_ERROR", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.Updater.Status())
	})

	mux.HandleFunc("/api/catalog", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		cat, err := s.Catalog.FetchCatalog(force)
		if err != nil {
			writeHTTPError(w, http.StatusBadGateway, "CATALOG_FETCH_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"total":         cat.Total,
			"mirrorBase":    cat.MirrorBase,
			"fonts":         cat.Fonts,
			"officialFonts": s.Catalog.FetchOfficialFonts(force),
			"installedIds":  s.Catalog.InstalledIDs(),
		})
	})

	mux.HandleFunc("/api/catalog/install", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		rec, err := s.Catalog.Install(body.ID)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "CATALOG_ERROR", err.Error())
			return
		}
		fontCount := s.Fonts.Refresh()
		writeJSON(w, http.StatusOK, map[string]any{
			"installed":    rec,
			"installedIds": s.Catalog.InstalledIDs(),
			"fontCount":    fontCount,
			"fonts":        s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/catalog/uninstall", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		if err := s.Catalog.Uninstall(body.ID); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "CATALOG_ERROR", err.Error())
			return
		}
		fontCount := s.Fonts.Refresh()
		writeJSON(w, http.StatusOK, map[string]any{
			"installedIds": s.Catalog.InstalledIDs(),
			"fontCount":    fontCount,
			"fonts":        s.Fonts.List(),
		})
	})

	mux.HandleFunc("/api/icc", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method == http.MethodPost {
			s.ICC.Refresh()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"profiles": s.ICC.List(),
			"dirs":     s.ICC.Dirs(),
		})
	})

	mux.HandleFunc("/api/assets", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method == http.MethodPost {
			s.Assets.Refresh()
		}
		kind := r.URL.Query().Get("kind")
		writeJSON(w, http.StatusOK, map[string]any{
			"dirs":   s.Assets.Dirs(),
			"assets": s.Assets.List(kind),
		})
	})

	mux.HandleFunc("/api/asset-dirs", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"dirs": s.Assets.Dirs()})
		case http.MethodPost:
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			count, err := s.Assets.AddDir(body.Path)
			if err != nil {
				writeHTTPError(w, http.StatusBadRequest, "ASSET_DIR_ERROR", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"dirs":       s.Assets.Dirs(),
				"assetCount": count,
				"assets":     s.Assets.List("all"),
			})
		case http.MethodDelete:
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			count := s.Assets.RemoveDir(body.Path)
			writeJSON(w, http.StatusOK, map[string]any{
				"dirs":       s.Assets.Dirs(),
				"assetCount": count,
				"assets":     s.Assets.List("all"),
			})
		default:
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	})

	mux.HandleFunc("/api/asset-dirs/pick", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		s.mu.RLock()
		pickDir := s.PickDir
		s.mu.RUnlock()
		if pickDir == nil {
			writeHTTPError(w, http.StatusNotImplemented, "PICKER_UNAVAILABLE", "native folder picker unavailable")
			return
		}
		dir, err := pickDir()
		if err != nil {
			writeHTTPError(w, http.StatusInternalServerError, "PICKER_ERROR", err.Error())
			return
		}
		if strings.TrimSpace(dir) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "dirs": s.Assets.Dirs()})
			return
		}
		count, err := s.Assets.AddDir(dir)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "ASSET_DIR_ERROR", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cancelled":  false,
			"added":      dir,
			"dirs":       s.Assets.Dirs(),
			"assetCount": count,
			"assets":     s.Assets.List("all"),
		})
	})

	mux.HandleFunc("/api/workspace-dirs", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"roots": s.Workspace.Roots()})
		case http.MethodPost:
			var body struct {
				Path string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			root, err := s.Workspace.AddRoot(body.Path)
			if err != nil {
				writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"added": root,
				"roots": s.Workspace.Roots(),
			})
		case http.MethodDelete:
			var body struct {
				RootID string `json:"rootId"`
				Path   string `json:"path"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			target := body.RootID
			if target == "" {
				target = body.Path
			}
			s.Workspace.RemoveRoot(target)
			writeJSON(w, http.StatusOK, map[string]any{"roots": s.Workspace.Roots()})
		default:
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	})

	mux.HandleFunc("/api/workspace-dirs/pick", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		s.mu.RLock()
		pickDir := s.PickDir
		s.mu.RUnlock()
		if pickDir == nil {
			writeHTTPError(w, http.StatusNotImplemented, "PICKER_UNAVAILABLE", "native folder picker unavailable")
			return
		}
		dir, err := pickDir()
		if err != nil {
			writeHTTPError(w, http.StatusInternalServerError, "PICKER_ERROR", err.Error())
			return
		}
		if strings.TrimSpace(dir) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "roots": s.Workspace.Roots()})
			return
		}
		root, err := s.Workspace.AddRoot(dir)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cancelled": false,
			"added":     root,
			"roots":     s.Workspace.Roots(),
		})
	})

	mux.HandleFunc("/api/workspace/files", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		rootID := r.URL.Query().Get("rootId")
		files, err := s.Workspace.ListFiles(rootID)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
			return
		}
		counts := s.Workspace.VersionCounts(rootID)
		for i := range files {
			files[i].VersionCount = counts[files[i].RelPath]
		}
		writeJSON(w, http.StatusOK, map[string]any{"files": files})
	})

	mux.HandleFunc("/api/workspace/versions", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		rootID := r.URL.Query().Get("rootId")
		relPath := r.URL.Query().Get("relPath")
		versions, err := s.Workspace.ListVersions(rootID, relPath)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
	})

	mux.HandleFunc("/api/workspace/restore", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			RootID    string `json:"rootId"`
			RelPath   string `json:"relPath"`
			VersionID string `json:"versionId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		entry, ver, err := s.Workspace.RestoreVersion(body.RootID, body.RelPath, body.VersionID)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
			return
		}
		s.recordAudit("local-gui", "workspace.restore", http.StatusOK, fmt.Sprintf("%s -> %s", entry.RelPath, body.VersionID))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": entry, "version": ver})
	})

	// Optional offline vision models management (local GUI only).
	mux.HandleFunc("/api/models", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{
				"models":       s.Models.List(),
				"storageBytes": s.Models.StorageBytes(),
			})
		case http.MethodDelete:
			var body struct {
				ModelID string `json:"modelId"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
				return
			}
			removed, err := s.Models.Remove(body.ModelID)
			if err != nil {
				writeHTTPError(w, http.StatusBadRequest, "MODEL_ERROR", err.Error())
				return
			}
			s.recordAudit("local-gui", "models.remove", http.StatusOK, body.ModelID)
			writeJSON(w, http.StatusOK, map[string]any{
				"removed":      removed,
				"models":       s.Models.List(),
				"storageBytes": s.Models.StorageBytes(),
			})
		default:
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	})

	mux.HandleFunc("/api/models/download", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			ModelID string `json:"modelId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		job, err := s.Models.StartDownload(body.ModelID, true)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "MODEL_ERROR", err.Error())
			return
		}
		s.recordAudit("local-gui", "models.download", http.StatusOK, body.ModelID)
		writeJSON(w, http.StatusOK, map[string]any{
			"job":          job,
			"models":       s.Models.List(),
			"storageBytes": s.Models.StorageBytes(),
		})
	})

	mux.HandleFunc("/api/models/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var body struct {
			JobID string `json:"jobId"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid request body")
			return
		}
		job, cancelled := s.Models.CancelJob(body.JobID)
		writeJSON(w, http.StatusOK, map[string]any{
			"cancelled":    cancelled,
			"job":          job,
			"models":       s.Models.List(),
			"storageBytes": s.Models.StorageBytes(),
		})
	})

	// PhotoDew Web JSON-RPC endpoint (compatible with apps/v2/src/host/agent-transport.ts).
	// Read-only font discovery is automatically authorized for allowlisted PhotoDew origins
	// (strict Origin check already passed in applyCORS), matching Figma Agent's zero-friction UX.
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		var req rpcRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, rpcReply{
				Error: &rpcError{Code: "INVALID_JSON", Message: err.Error()},
			})
			return
		}
		readOnlyRpc := req.Method == "agent.hello" ||
			req.Method == "agent.pair" ||
			req.Method == "agent.ping" ||
			req.Method == "agent.fonts.list" ||
			req.Method == "agent.fonts.refresh" ||
			req.Method == "agent.icc.list" ||
			req.Method == "agent.icc.refresh" ||
			req.Method == "agent.models.list"
		paired := s.checkToken(r)
		if !readOnlyRpc && !paired {
			s.recordAudit(origin, req.Method, http.StatusUnauthorized, "invalid pairing token")
			writeJSON(w, http.StatusUnauthorized, rpcReply{
				ID:    req.ID,
				Error: &rpcError{Code: "AGENT_UNAUTHORIZED", Message: "Invalid or missing pairing token"},
			})
			return
		}
		reply := s.dispatchRPC(origin, paired, req)
		writeJSON(w, http.StatusOK, reply)
	})

	setBinarySecurityHeaders := func(w http.ResponseWriter) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", "attachment")
	}

	// Stream raw system font binary by fontRef (never accepts file paths).
	// Protected by strict Origin allowlist in applyCORS.
	mux.HandleFunc("/fonts/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		ref := strings.TrimPrefix(r.URL.Path, "/fonts/")
		f, finfo, entry, shaHex, ok := s.openFontStream(ref)
		if !ok {
			writeHTTPError(w, http.StatusNotFound, "FONT_NOT_FOUND", "font not found")
			return
		}
		defer f.Close()
		if origin != "" {
			s.recordAudit(origin, "agent.fonts.file", http.StatusOK, entry.Family)
		}
		setBinarySecurityHeaders(w)
		w.Header().Set("Content-Type", fonts.MimeForFormat(entry.Format))
		w.Header().Set("X-Font-SHA256", shaHex)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, entry.Family+"."+entry.Format, finfo.ModTime(), f)
	})

	// Stream raw ICC color profile binary by profileRef (strict Origin allowlist).
	mux.HandleFunc("/icc/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		ref := strings.TrimPrefix(r.URL.Path, "/icc/")
		f, finfo, entry, ok := s.openICCStream(ref)
		if !ok {
			writeHTTPError(w, http.StatusNotFound, "PROFILE_NOT_FOUND", "ICC profile not found")
			return
		}
		defer f.Close()
		if origin != "" {
			s.recordAudit(origin, "agent.icc.file", http.StatusOK, entry.Name)
		}
		setBinarySecurityHeaders(w)
		w.Header().Set("Content-Type", "application/vnd.iccprofile")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, entry.Name+".icc", finfo.ModTime(), f)
	})

	// Stream raw local creative asset by assetRef (strict Origin allowlist + pairing token).
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		if !s.checkToken(r) {
			s.recordAudit(origin, "agent.assets.file", http.StatusUnauthorized, "invalid pairing token")
			writeHTTPError(w, http.StatusUnauthorized, "AGENT_UNAUTHORIZED", "Invalid or missing pairing token")
			return
		}
		ref := strings.TrimPrefix(r.URL.Path, "/assets/")
		f, finfo, entry, ok := s.openAssetStream(ref)
		if !ok {
			writeHTTPError(w, http.StatusNotFound, "ASSET_NOT_FOUND", "asset not found")
			return
		}
		defer f.Close()
		if origin != "" {
			s.recordAudit(origin, "agent.assets.file", http.StatusOK, entry.Name)
		}
		setBinarySecurityHeaders(w)
		w.Header().Set("Content-Type", assets.MimeForExt("."+entry.Ext))
		w.Header().Set("Cache-Control", "private, max-age=600")
		http.ServeContent(w, r, entry.Name, finfo.ModTime(), f)
	})

	// Stream installed ONNX model binary by modelId (strict Origin allowlist).
	mux.HandleFunc("/models/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		modelID := strings.TrimPrefix(r.URL.Path, "/models/")
		f, finfo, info, ok := s.Models.OpenModelFile(modelID)
		if !ok {
			writeHTTPError(w, http.StatusNotFound, "MODEL_NOT_FOUND", "model not found")
			return
		}
		defer f.Close()
		if origin != "" {
			s.recordAudit(origin, "agent.models.file", http.StatusOK, info.ID)
		}
		setBinarySecurityHeaders(w)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, info.File, finfo.ModTime(), f)
	})

	// Upload raw RGBA image artifact for local ONNX inference (strict Origin + pairing token).
	mux.HandleFunc("/artifacts", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		origin := r.Header.Get("Origin")
		if !s.checkToken(r) {
			s.recordAudit(origin, "artifacts.upload", http.StatusUnauthorized, "invalid pairing token")
			writeHTTPError(w, http.StatusUnauthorized, "AGENT_UNAUTHORIZED", "Invalid or missing pairing token")
			return
		}
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		rawW := strings.TrimSpace(r.Header.Get("X-PhotoDew-Width"))
		if rawW == "" {
			rawW = strings.TrimSpace(r.Header.Get("X-Photoia-Width"))
		}
		rawH := strings.TrimSpace(r.Header.Get("X-PhotoDew-Height"))
		if rawH == "" {
			rawH = strings.TrimSpace(r.Header.Get("X-Photoia-Height"))
		}
		width, errW := strconv.Atoi(rawW)
		height, errH := strconv.Atoi(rawH)
		if errW != nil || errH != nil || width <= 0 || height <= 0 {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_DIMENSIONS", "missing or invalid X-PhotoDew-Width/Height")
			return
		}
		if width > 16384 || height > 16384 || int64(width)*int64(height)*4 > models.MaxArtifactBytes {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_ARTIFACT", "artifact exceeds size limit")
			return
		}
		expected := width * height * 4
		limited := http.MaxBytesReader(w, r.Body, int64(expected)+1)
		body := make([]byte, expected)
		n, err := io.ReadFull(limited, body)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				writeHTTPError(w, http.StatusBadRequest, "INVALID_ARTIFACT", fmt.Sprintf("RGBA byte length mismatch: got %d, expected %d", n, expected))
				return
			}
			writeHTTPError(w, http.StatusBadRequest, "READ_ERROR", err.Error())
			return
		}
		var extra [1]byte
		if en, _ := limited.Read(extra[:]); en > 0 {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_ARTIFACT", fmt.Sprintf("RGBA byte length mismatch: got >%d, expected %d", expected, expected))
			return
		}
		meta, err := s.Models.Artifacts.PutRGBA(body, width, height)
		if err != nil {
			writeHTTPError(w, http.StatusBadRequest, "INVALID_ARTIFACT", err.Error())
			return
		}
		s.recordAudit(origin, "artifacts.upload", http.StatusOK, fmt.Sprintf("%dx%d (%d B)", width, height, meta.Bytes))
		writeJSON(w, http.StatusOK, map[string]any{
			"artifactId": meta.ArtifactID,
			"sha256":     meta.SHA256,
			"bytes":      meta.Bytes,
		})
	})

	// Download artifact binary (e.g. inference alpha mask) by artifactId (strict Origin + pairing token).
	mux.HandleFunc("/artifacts/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		origin := r.Header.Get("Origin")
		if !s.checkToken(r) {
			s.recordAudit(origin, "artifacts.get", http.StatusUnauthorized, "invalid pairing token")
			writeHTTPError(w, http.StatusUnauthorized, "AGENT_UNAUTHORIZED", "Invalid or missing pairing token")
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/artifacts/")
		art, ok := s.Models.Artifacts.Get(id)
		if !ok {
			writeHTTPError(w, http.StatusNotFound, "ARTIFACT_NOT_FOUND", "artifact not found")
			return
		}
		s.recordAudit(origin, "artifacts.get", http.StatusOK, fmt.Sprintf("%s (%d B)", id, art.Bytes))
		mime := art.Mime
		if mime == "" {
			mime = "application/octet-stream"
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(art.Data)
	})

	// Direct workspace file read/save (strict Origin allowlist + mandatory pairing token).
	mux.HandleFunc("/workspace/file", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		origin := r.Header.Get("Origin")
		if !s.checkToken(r) {
			s.recordAudit(origin, "workspace."+r.Method, http.StatusUnauthorized, "invalid pairing token")
			writeHTTPError(w, http.StatusUnauthorized, "AGENT_UNAUTHORIZED", "Invalid or missing pairing token")
			return
		}
		rootID := r.URL.Query().Get("rootId")
		relPath := r.URL.Query().Get("relPath")
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			f, finfo, entry, err := s.Workspace.OpenFile(rootID, relPath)
			if err != nil {
				s.recordAudit(origin, "workspace.read", http.StatusBadRequest, err.Error())
				writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
				return
			}
			defer f.Close()
			s.recordAudit(origin, "workspace.read", http.StatusOK, entry.RelPath)
			setBinarySecurityHeaders(w)
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, entry.Name, finfo.ModTime(), f)
		case http.MethodPut:
			kind := r.URL.Query().Get("kind")
			label := r.URL.Query().Get("label")
			limited := http.MaxBytesReader(w, r.Body, workspace.MaxWriteBytes+1)
			entry, ver, err := s.Workspace.WriteFileVersionedStream(rootID, relPath, limited, kind, label)
			if err != nil {
				s.recordAudit(origin, "workspace.write", http.StatusBadRequest, err.Error())
				writeHTTPError(w, http.StatusBadRequest, "WORKSPACE_ERROR", err.Error())
				return
			}
			s.recordAudit(origin, "workspace.write", http.StatusOK, fmt.Sprintf("%s (%d B)", entry.RelPath, entry.SizeBytes))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file": entry, "version": ver})
		default:
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	})

	// SSE event stream for AgentTransport.
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		if !s.checkToken(r) {
			writeHTTPError(w, http.StatusUnauthorized, "AGENT_UNAUTHORIZED", "Invalid or missing pairing token")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		fmt.Fprintf(w, "event: ready\ndata: {\"agentVersion\":%q}\n\n", AgentVersion)
		flusher.Flush()

		ch := make(chan []byte, 32)
		s.sseMu.Lock()
		if s.sseClients == nil {
			s.sseClients = make(map[chan []byte]struct{})
		}
		s.sseClients[ch] = struct{}{}
		s.sseMu.Unlock()
		defer func() {
			s.sseMu.Lock()
			delete(s.sseClients, ch)
			s.sseMu.Unlock()
		}()

		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				_, _ = w.Write(msg)
				flusher.Flush()
			case <-ticker.C:
				fmt.Fprint(w, ": keepalive\n\n")
				flusher.Flush()
			}
		}
	})

	if s.GuiFS != nil {
		fileServer := http.FileServer(http.FS(s.GuiFS))
		mux.Handle("/", fileServer)
	}

	return s.requireLoopbackHost(mux)
}

func (s *Server) dispatchRPC(origin string, paired bool, req rpcRequest) rpcReply {
	switch req.Method {
	case "agent.hello":
		s.recordAudit(origin, req.Method, http.StatusOK, "handshake")
		return rpcReply{
			ID: req.ID,
			Result: map[string]any{
				"agentVersion":    AgentVersion,
				"protocolVersion": ProtocolVersion,
				"paired":          paired,
				"capabilities": []map[string]any{
					{"id": "fonts", "available": true},
					{"id": "icc", "available": true},
					{"id": "assets", "available": true},
					{"id": "workspace", "available": true},
					{"id": "models", "available": true},
					{"id": "ml", "available": true},
				},
			},
		}
	case "agent.pair":
		var p struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		expected := s.currentToken()
		if !constantTimeTokenEqual(strings.TrimSpace(p.Code), expected) {
			s.recordAudit(origin, req.Method, http.StatusUnauthorized, "invalid pairing code")
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "AGENT_UNAUTHORIZED", Message: "Invalid pairing code"}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, "paired")
		return rpcReply{ID: req.ID, Result: map[string]any{"token": expected}}
	case "agent.unpair":
		s.rotateTokenAndDisconnectSSE()
		s.recordAudit(origin, req.Method, http.StatusOK, "unpaired")
		return rpcReply{ID: req.ID, Result: map[string]any{"ok": true}}
	case "agent.ping":
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"ok": true, "ts": time.Now().UnixMilli()},
		}
	case "agent.fonts.list":
		list := s.Fonts.List()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%d fonts", len(list)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"fonts": list},
		}
	case "agent.fonts.refresh":
		count := s.Fonts.Refresh()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("rescanned %d fonts", count))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"fonts": s.Fonts.List()},
		}
	case "agent.icc.list":
		list := s.ICC.List()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%d profiles", len(list)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"profiles": list},
		}
	case "agent.icc.refresh":
		count := s.ICC.Refresh()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("rescanned %d profiles", count))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"profiles": s.ICC.List()},
		}
	case "agent.assets.list":
		var p struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(req.Params, &p)
		list := s.Assets.List(p.Kind)
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%d assets", len(list)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"assets": list},
		}
	case "agent.assets.refresh":
		count := s.Assets.Refresh()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("rescanned %d assets", count))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"assets": s.Assets.List("all")},
		}
	case "agent.workspace.roots":
		roots := s.Workspace.Roots()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%d roots", len(roots)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"roots": roots},
		}
	case "agent.workspace.list":
		var p struct {
			RootID string `json:"rootId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		files, err := s.Workspace.ListFiles(p.RootID)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "WORKSPACE_ERROR", Message: err.Error()}}
		}
		counts := s.Workspace.VersionCounts(p.RootID)
		for i := range files {
			files[i].VersionCount = counts[files[i].RelPath]
		}
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%s: %d files", p.RootID, len(files)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"files": files},
		}
	case "agent.workspace.read":
		var p struct {
			RootID  string `json:"rootId"`
			RelPath string `json:"relPath"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		data, entry, err := s.Workspace.ReadFile(p.RootID, p.RelPath)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "WORKSPACE_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, entry.RelPath)
		return rpcReply{
			ID: req.ID,
			Result: map[string]any{
				"file":       entry,
				"dataBase64": base64.StdEncoding.EncodeToString(data),
			},
		}
	case "agent.workspace.write":
		var p struct {
			RootID     string `json:"rootId"`
			RelPath    string `json:"relPath"`
			DataBase64 string `json:"dataBase64"`
			Kind       string `json:"kind"`
			Label      string `json:"label"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		raw, err := base64.StdEncoding.DecodeString(p.DataBase64)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_BASE64", Message: err.Error()}}
		}
		entry, ver, err := s.Workspace.WriteFileVersioned(p.RootID, p.RelPath, raw, p.Kind, p.Label)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "WORKSPACE_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%s (%d B)", entry.RelPath, entry.SizeBytes))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"ok": true, "file": entry, "version": ver},
		}
	case "agent.workspace.versions":
		var p struct {
			RootID  string `json:"rootId"`
			RelPath string `json:"relPath"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		versions, err := s.Workspace.ListVersions(p.RootID, p.RelPath)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "WORKSPACE_ERROR", Message: err.Error()}}
		}
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"versions": versions},
		}
	case "agent.workspace.restore":
		var p struct {
			RootID    string `json:"rootId"`
			RelPath   string `json:"relPath"`
			VersionID string `json:"versionId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		entry, ver, err := s.Workspace.RestoreVersion(p.RootID, p.RelPath, p.VersionID)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "WORKSPACE_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%s -> %s", entry.RelPath, p.VersionID))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"ok": true, "file": entry, "version": ver},
		}
	case "agent.models.list":
		list := s.Models.List()
		s.recordAudit(origin, req.Method, http.StatusOK, fmt.Sprintf("%d models", len(list)))
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"models": list},
		}
	case "agent.models.download":
		var p struct {
			ModelID         string `json:"modelId"`
			LicenseAccepted *bool  `json:"licenseAccepted"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		accepted := true
		if p.LicenseAccepted != nil {
			accepted = *p.LicenseAccepted
		}
		job, err := s.Models.StartDownload(p.ModelID, accepted)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "MODEL_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, p.ModelID)
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"job": job},
		}
	case "agent.models.remove":
		var p struct {
			ModelID string `json:"modelId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		removed, err := s.Models.Remove(p.ModelID)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "MODEL_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, p.ModelID)
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"removed": removed},
		}
	case "agent.model.infer":
		var p struct {
			ModelID    string `json:"modelId"`
			ArtifactID string `json:"artifactId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		job, err := s.Models.StartInfer(p.ModelID, p.ArtifactID)
		if err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INFER_ERROR", Message: err.Error()}}
		}
		s.recordAudit(origin, req.Method, http.StatusOK, p.ModelID)
		return rpcReply{
			ID:     req.ID,
			Result: map[string]any{"job": job},
		}
	case "agent.jobs.get":
		var p struct {
			JobID string `json:"jobId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		job, ok := s.Models.GetJob(p.JobID)
		if !ok {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "JOB_NOT_FOUND", Message: "Unknown job: " + p.JobID}}
		}
		return rpcReply{ID: req.ID, Result: job}
	case "agent.model.cancel":
		var p struct {
			JobID string `json:"jobId"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcReply{ID: req.ID, Error: &rpcError{Code: "INVALID_PARAMS", Message: err.Error()}}
		}
		job, cancelled := s.Models.CancelJob(p.JobID)
		res := map[string]any{"cancelled": cancelled}
		if job.ID != "" {
			res["job"] = job
		}
		return rpcReply{ID: req.ID, Result: res}
	default:
		s.recordAudit(origin, req.Method, http.StatusNotFound, "unknown method")
		return rpcReply{
			ID:    req.ID,
			Error: &rpcError{Code: "METHOD_NOT_FOUND", Message: "Unknown method: " + req.Method},
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeHTTPError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": rpcError{
			Code:    code,
			Message: message,
		},
	})
}
