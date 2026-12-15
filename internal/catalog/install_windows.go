// SPDX-License-Identifier: MIT
//go:build windows

package catalog

import (
	"os/exec"
)

func registerUserFontOS(displayName, fullPath string) {
	_ = exec.Command(
		"reg", "add",
		`HKCU\Software\Microsoft\Windows NT\CurrentVersion\Fonts`,
		"/v", displayName+" (TrueType)",
		"/t", "REG_SZ",
		"/d", fullPath,
		"/f",
	).Run()
}

func unregisterUserFontOS(_ string) {}

func refreshOSFontCache() {}
