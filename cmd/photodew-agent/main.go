// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Utteria/photodew-agent/internal/desktop"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/gui"
	"github.com/Utteria/photodew-agent/internal/i18n"
	"github.com/Utteria/photodew-agent/internal/models"
	"github.com/Utteria/photodew-agent/internal/server"
)

func listenLoopback(addr string, srv *server.Server) (net.Listener, string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	actualAddr := ln.Addr().String()
	srv.Addr = actualAddr
	return ln, actualAddr, nil
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("photodew-agent v%s (%s/%s)\n", server.AgentVersion, runtime.GOOS, runtime.GOARCH)
			return
		case "check-runtime":
			libPath, err := models.VerifyBundledRuntime()
			if err != nil {
				log.Fatalf("bundled ONNX runtime verification failed: %v", err)
			}
			fmt.Printf("ONNX Runtime verified: %s\n", libPath)
			return
		case "fonts":
			reg := fonts.NewRegistry()
			list := reg.List()
			fmt.Printf("Found %d system font(s):\n", len(list))
			for _, f := range list {
				fmt.Printf("  %s (%s) [%s] ref=%s\n", f.Family, f.Style, f.Format, f.FontRef)
			}
			return
		}
	}

	fs := flag.NewFlagSet("photodew-agent", flag.ExitOnError)
	port := fs.Int("port", 43123, "Loopback port to listen on (127.0.0.1 only)")
	token := fs.String("token", "", "Optional fixed pairing token (random if omitted)")
	headless := fs.Bool("headless", false, "Run headless daemon without desktop window")
	extraDirs := fs.String("font-dirs", "", "Comma-separated extra font directories")
	allowDevOrigins := fs.Bool("allow-dev-origins", false, "Allow local http://localhost and http://127.0.0.1 origins for development")

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
		*headless = true
	}
	_ = fs.Parse(args)

	var extra []string
	for _, d := range strings.Split(*extraDirs, ",") {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			extra = append(extra, trimmed)
		}
	}

	reg := fonts.NewRegistry(extra...)
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	srv := server.New(addr, *token, reg, gui.Assets())
	if *allowDevOrigins {
		srv.EnableDevOrigins()
	}
	sysLocale := i18n.DetectSystemLocale()
	srv.Locale = sysLocale

	ln, addr, err := listenLoopback(addr, srv)
	if err != nil {
		log.Fatalf("failed to listen on %s: %v", addr, err)
	}

	endpoint := "http://" + addr
	log.Printf("PhotoDew Agent v%s listening on %s", server.AgentVersion, endpoint)
	log.Printf("Scanned %d system fonts", len(reg.List()))

	handler := srv.Handler()
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	shutdownHTTP := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("graceful shutdown error: %v", err)
		}
	}

	if *headless {
		serveErr := make(chan error, 1)
		go func() {
			serveErr <- httpSrv.Serve(ln)
		}()
		select {
		case err := <-serveErr:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("server stopped: %v", err)
			}
		case <-sigCtx.Done():
			log.Printf("received shutdown signal, stopping loopback server...")
			shutdownHTTP()
			if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("server stopped: %v", err)
			}
		}
		return
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("loopback server exited: %v", err)
		}
	}()

	go func() {
		<-sigCtx.Done()
		log.Printf("received shutdown signal, shutting down...")
		shutdownHTTP()
	}()

	if err := desktop.Run(desktop.Config{
		Assets:        gui.Assets(),
		Handler:       handler,
		Version:       server.AgentVersion,
		Endpoint:      addr,
		InitialLocale: sysLocale,
		OnRescan: func() int {
			return reg.Refresh()
		},
		BindDirPicker: func(picker func() (string, error)) {
			srv.SetPickDir(picker)
		},
		BindOpenURL: func(opener func(url string)) {
			srv.SetOpenURL(opener)
		},
		BindLocaleUpdater: func(updater func(locale string)) {
			srv.SetOnLocaleChange(updater)
		},
		BindQuit: func(quitter func()) {
			srv.Updater.SetOnRequestQuit(quitter)
		},
	}); err != nil {
		shutdownHTTP()
		log.Fatalf("desktop app exited: %v", err)
	}
	shutdownHTTP()
}
