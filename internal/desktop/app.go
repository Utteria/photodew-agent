// SPDX-License-Identifier: MIT
package desktop

import (
	"context"
	_ "embed"
	"io/fs"
	"net/http"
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

// Run launches the native Wails v2 desktop window with system menu bar tray support.
func Run(cfg Config) error {
	app := &desktopApp{cfg: cfg}
	assetHandler := cfg.Handler
	if assetHandler != nil && cfg.Endpoint != "" {
		base := assetHandler
		assetHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// In-process Wails WebView requests arrive with Host "wails.localhost"
			// (verified by Wails' ExpectedWebViewHost) and never traverse TCP.
			if r.Host == "wails.localhost" || strings.HasPrefix(r.Host, "wails.localhost:") {
				r2 := r.Clone(r.Context())
				r2.Host = cfg.Endpoint
				base.ServeHTTP(w, r2)
				return
			}
			base.ServeHTTP(w, r)
		})
	}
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
