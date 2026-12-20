// SPDX-License-Identifier: MIT
package desktop

import (
	"context"
	_ "embed"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/Utteria/photodew-agent/internal/i18n"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed tray-icon.png
var trayIconPNG []byte

// Config holds dependencies for the native desktop window and menu bar tray.
type Config struct {
	Assets            fs.FS
	Handler           http.Handler
	Version           string
	Endpoint          string
	InitialLocale     string
	OnRescan          func() int
	BindDirPicker     func(picker func() (string, error))
	BindOpenURL       func(opener func(url string))
	BindLocaleUpdater func(updater func(locale string))
	BindQuit          func(quitter func())
}

type desktopApp struct {
	mu       sync.RWMutex
	ctx      context.Context
	cfg      Config
	locale   string
	quitting bool
}

func (a *desktopApp) getLocale() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.locale
}

func (a *desktopApp) startup(ctx context.Context) {
	a.mu.Lock()
	a.ctx = ctx
	a.locale = i18n.Normalize(a.cfg.InitialLocale)
	initialLocale := a.locale
	a.mu.Unlock()

	if a.cfg.BindDirPicker != nil {
		a.cfg.BindDirPicker(func() (string, error) {
			labels := i18n.TrayFor(a.getLocale())
			return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
				Title: labels.PickDirTitle,
			})
		})
	}
	if a.cfg.BindOpenURL != nil {
		a.cfg.BindOpenURL(func(url string) {
			if a.ctx != nil {
				runtime.BrowserOpenURL(a.ctx, url)
			}
		})
	}
	if a.cfg.BindLocaleUpdater != nil {
		a.cfg.BindLocaleUpdater(func(locale string) {
			norm := i18n.Normalize(locale)
			a.mu.Lock()
			a.locale = norm
			a.mu.Unlock()
			updateTrayLabels(a.cfg.Endpoint, i18n.TrayFor(norm))
		})
	}
	if a.cfg.BindQuit != nil {
		a.cfg.BindQuit(func() {
			a.mu.Lock()
			a.quitting = true
			a.mu.Unlock()
			if a.ctx != nil {
				runtime.Quit(a.ctx)
			}
		})
	}
	startTray(trayIconPNG, a.cfg.Endpoint, i18n.TrayFor(initialLocale), trayCallbacks{
		onShow: func() {
			if a.ctx == nil {
				return
			}
			runtime.Show(a.ctx)
			runtime.WindowUnminimise(a.ctx)
			runtime.WindowShow(a.ctx)
		},
		onRescan: func() {
			if a.cfg.OnRescan != nil {
				a.cfg.OnRescan()
			}
			if a.ctx != nil {
				runtime.WindowReloadApp(a.ctx)
			}
		},
		onOpenWeb: func() {
			if a.ctx != nil {
				runtime.BrowserOpenURL(a.ctx, "https://photodew.com")
			}
		},
		onQuit: func() {
			a.mu.Lock()
			a.quitting = true
			a.mu.Unlock()
			stopTray()
			if a.ctx != nil {
				runtime.Quit(a.ctx)
			}
			go func() {
				time.Sleep(1500 * time.Millisecond)
				os.Exit(0)
			}()
		},
	})
}

func (a *desktopApp) shutdown(_ context.Context) {
	stopTray()
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isWailsWebViewHost(rawHost string) bool {
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		return false
	}
	host := rawHost
	if strings.Contains(rawHost, ":") {
		h, p, err := net.SplitHostPort(rawHost)
		if err != nil || !isAllDigits(p) {
			return false
		}
		host = h
	}
	host = strings.ToLower(host)
	return host == "wails" || host == "wails.localhost"
}

func isWailsWebViewOrigin(rawOrigin string) bool {
	rawOrigin = strings.TrimSpace(rawOrigin)
	if rawOrigin == "" {
		return false
	}
	u, err := url.Parse(rawOrigin)
	if err != nil || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if strings.Contains(u.Host, ":") {
		_, p, err := net.SplitHostPort(u.Host)
		if err != nil || !isAllDigits(p) {
			return false
		}
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "wails":
		return host == "wails" || host == "wails.localhost"
	case "http":
		return host == "wails.localhost"
	default:
		return false
	}
}

// wrapDesktopAPIHandler adapts in-process Wails v2 WebView requests (which arrive
// via AssetServer.Handler and never traverse TCP) so production Wails hosts/origins
// map to the local loopback endpoint without relaxing external TCP validation.
func wrapDesktopAPIHandler(endpoint string, apiHandler http.Handler) http.Handler {
	endpoint = strings.TrimSpace(endpoint)
	if apiHandler == nil || endpoint == "" {
		return apiHandler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rewriteHost := isWailsWebViewHost(r.Host)
		rewriteOrigin := isWailsWebViewOrigin(r.Header.Get("Origin"))
		if !rewriteHost && !rewriteOrigin {
			apiHandler.ServeHTTP(w, r)
			return
		}
		r2 := r.Clone(r.Context())
		if rewriteHost {
			r2.Host = endpoint
			if r2.URL != nil && r2.URL.Host != "" {
				r2.URL.Host = endpoint
			}
		}
		if rewriteOrigin {
			r2.Header.Set("Origin", "http://"+endpoint)
		}
		apiHandler.ServeHTTP(w, r2)
	})
}

// Run launches the native Wails v2 desktop window with system menu bar tray support.
func Run(cfg Config) error {
	app := &desktopApp{cfg: cfg}
	assetHandler := wrapDesktopAPIHandler(cfg.Endpoint, cfg.Handler)
	return wails.Run(&options.App{
		Title:             "PhotoDew Agent",
		Width:             960,
		Height:            680,
		MinWidth:          760,
		MinHeight:         540,
		HideWindowOnClose: goruntime.GOOS == "darwin",
		BackgroundColour:  &options.RGBA{R: 244, G: 243, B: 239, A: 255},
		AssetServer: &assetserver.Options{
			Assets:  cfg.Assets,
			Handler: assetHandler,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Mac: &mac.Options{
			TitleBar: mac.TitleBarDefault(),
			About: &mac.AboutInfo{
				Title:   "PhotoDew Agent",
				Message: "Local System Font Bridge for photodew.com · MIT Open Source",
				Icon:    trayIconPNG,
			},
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
		},
	})
}
