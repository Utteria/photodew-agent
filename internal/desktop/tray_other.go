// SPDX-License-Identifier: MIT
//go:build !darwin

package desktop

import "github.com/Utteria/photodew-agent/internal/i18n"

type trayCallbacks struct {
	onShow    func()
	onRescan  func()
	onOpenWeb func()
	onQuit    func()
}

func startTray(_ []byte, _ string, _ i18n.TrayStrings, _ trayCallbacks) {}

func updateTrayLabels(_ string, _ i18n.TrayStrings) {}

func stopTray() {}
