// SPDX-License-Identifier: MIT
//go:build !darwin

package desktop

type trayCallbacks struct {
	onShow    func()
	onRescan  func()
	onOpenWeb func()
	onQuit    func()
}

func startTray(_ []byte, _ string, _ trayCallbacks) {}

func stopTray() {}
