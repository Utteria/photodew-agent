// SPDX-License-Identifier: MIT
package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Utteria/photodew-agent/internal/catalog"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/i18n"
)

const (
	AgentVersion    = "0.4.2"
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
	GuiFS          fs.FS
	PickDir        func() (string, error)
	OpenURL        func(url string)
	OnLocaleChange func(locale string)
	Locale         string

	mu       sync.RWMutex
	auditLog []AuditEntry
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
		"http://localhost",
		"http://127.0.0.1",
	}
}

func New(addr, token string, reg *fonts.Registry, guiFS fs.FS) *Server {
	if token == "" {
		token = GenerateToken()
	}
	return &Server{
		Addr:           addr,
		Token:          token,
		AllowedOrigins: DefaultAllowedOrigins(),
		Fonts:          reg,
		Catalog:        catalog.NewManager(catalog.DefaultMirrorBase),
		GuiFS:          guiFS,
		auditLog:       make([]AuditEntry, 0, 100),
	}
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

func (s *Server) isLocalGUIOrigin(origin string) bool {
	if origin == "" {
		return true // Same-origin / native WebView / CLI
	}
	if origin == "http://"+s.Addr {
		return true
	}
	// Wails v2 embedded asset server origins on macOS / Windows / Linux
	if origin == "wails://wails.localhost" ||
		strings.HasPrefix(origin, "wails://wails.localhost:") ||
		origin == "http://wails.localhost" ||
		strings.HasPrefix(origin, "http://wails.localhost:") {
		return true
	}
	return false
}

func (s *Server) applyLocalGUIOnly(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if !s.isLocalGUIOrigin(origin) {
		s.recordAudit(origin, r.Method+" "+r.URL.Path, http.StatusForbidden, "local dashboard api rejected external origin")
		http.Error(w, "origin not allowed", http.StatusForbidden)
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
	for _, allowed := range s.AllowedOrigins {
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
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Photoia-Token")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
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
	if tok := r.Header.Get("X-Photoia-Token"); tok != "" {
		return tok == s.Token
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ") == s.Token
	}
	if q := r.URL.Query().Get("token"); q != "" {
		return q == s.Token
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
		writeJSON(w, http.StatusOK, map[string]any{
			"agentVersion":    AgentVersion,
			"protocolVersion": ProtocolVersion,
			"locale":          s.currentLocale(),
			"endpoint":        "http://" + s.Addr,
			"token":           s.Token,
			"fontCount":       len(s.Fonts.List()),
			"fontDirs":        s.Fonts.Dirs(),
			"customDirs":      s.Fonts.CustomDirs(),
			"allowedOrigins":  s.AllowedOrigins,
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
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
				return
			}
			count, err := s.Fonts.AddDir(body.Path)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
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
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/font-dirs/pick", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.mu.RLock()
		pickDir := s.PickDir
		s.mu.RUnlock()
		if pickDir == nil {
			writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "native folder picker unavailable"})
			return
		}
		dir, err := pickDir()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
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
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
			return
		}
		parsed, err := url.Parse(strings.TrimSpace(body.URL))
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "only https URLs are allowed"})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 520<<20)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid multipart upload"})
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing font file"})
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 513<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "failed to read uploaded file"})
			return
		}
		res, err := s.Catalog.ImportFontBytes(header.Filename, data)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
			return
		}
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "cannot resolve home directory"})
			return
		}
		downloadsDir := filepath.Clean(filepath.Join(home, "Downloads"))
		target := filepath.Clean(strings.TrimSpace(body.Path))
		rel, relErr := filepath.Rel(downloadsDir, target)
		if relErr != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "path must be inside Downloads directory"})
			return
		}
		res, err := s.Catalog.ImportLocalFile(target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Locale string `json:"locale"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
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

	mux.HandleFunc("/api/catalog", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyLocalGUIOnly(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		cat, err := s.Catalog.FetchCatalog(force)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
			return
		}
		rec, err := s.Catalog.Install(body.ID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
			return
		}
		if err := s.Catalog.Uninstall(body.ID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		fontCount := s.Fonts.Refresh()
		writeJSON(w, http.StatusOK, map[string]any{
			"installedIds": s.Catalog.InstalledIDs(),
			"fontCount":    fontCount,
			"fonts":        s.Fonts.List(),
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
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
		readOnlyFontRpc := req.Method == "agent.hello" ||
			req.Method == "agent.ping" ||
			req.Method == "agent.fonts.list" ||
			req.Method == "agent.fonts.refresh"
		if !readOnlyFontRpc && !s.checkToken(r) {
			s.recordAudit(origin, req.Method, http.StatusUnauthorized, "invalid pairing token")
			writeJSON(w, http.StatusUnauthorized, rpcReply{
				Error: &rpcError{Code: "AGENT_UNAUTHORIZED", Message: "Invalid or missing pairing token"},
			})
			return
		}
		reply := s.dispatchRPC(origin, req)
		writeJSON(w, http.StatusOK, reply)
	})

	// Stream raw system font binary by fontRef (never accepts file paths).
	// Protected by strict Origin allowlist in applyCORS.
	mux.HandleFunc("/fonts/", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		origin := r.Header.Get("Origin")
		ref := strings.TrimPrefix(r.URL.Path, "/fonts/")
		data, entry, ok := s.Fonts.ReadFontFile(ref)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if origin != "" {
			s.recordAudit(origin, "agent.fonts.file", http.StatusOK, entry.Family)
		}
		w.Header().Set("Content-Type", fonts.MimeForFormat(entry.Format))
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})

	// SSE event stream for AgentTransport.
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		if !s.applyCORS(w, r) {
			return
		}
		if !s.checkToken(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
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
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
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

	return mux
}

func (s *Server) dispatchRPC(origin string, req rpcRequest) rpcReply {
	switch req.Method {
	case "agent.hello":
		s.recordAudit(origin, req.Method, http.StatusOK, "handshake")
		return rpcReply{
			ID: req.ID,
			Result: map[string]any{
				"agentVersion":    AgentVersion,
				"protocolVersion": ProtocolVersion,
				"paired":          true,
				"capabilities": []map[string]any{
					{"id": "fonts", "available": true},
				},
			},
		}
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
