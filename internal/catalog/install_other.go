// SPDX-License-Identifier: MIT
//go:build !windows

package catalog

import (
	"os/exec"
	"runtime"
)

func registerUserFontOS(_, _ string) {}

func unregisterUserFontOS(_ string) {}

func refreshOSFontCache() {
	if runtime.GOOS == "linux" {
		_ = exec.Command("fc-cache", "-f").Run()
	}
}
