// SPDX-License-Identifier: MIT
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/gui"
	"github.com/Utteria/photodew-agent/internal/server"
)

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("photodew-agent v%s (%s/%s)\n", server.AgentVersion, runtime.GOOS, runtime.GOARCH)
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
	headless := fs.Bool("headless", false, "Run without opening the local UI dashboard")
	extraDirs := fs.String("font-dirs", "", "Comma-separated extra font directories")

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

	url := "http://" + addr
	log.Printf("PhotoDew Agent v%s listening on %s", server.AgentVersion, url)
	log.Printf("Scanned %d system fonts", len(reg.List()))
	log.Printf("Pairing token: %s", srv.Token)

	if !*headless {
		openBrowser(url)
	}

	if err := http.ListenAndServe(addr, srv.Handler()); err != nil {
		log.Fatalf("server stopped: %v", err)
	}
}
