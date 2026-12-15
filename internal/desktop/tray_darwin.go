// SPDX-License-Identifier: MIT
//go:build darwin

package desktop

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework UniformTypeIdentifiers

#include <stdlib.h>
void pdTrayStart(const void *iconBytes, int iconLen, const char *statusText);
void pdTrayStop(void);
*/
import "C"

import (
	"sync"
	"unsafe"
)

type trayCallbacks struct {
	onShow    func()
	onRescan  func()
	onOpenWeb func()
	onQuit    func()
}

var (
	trayMu sync.RWMutex
	trayCB trayCallbacks
)

//export pdTrayOnShow
func pdTrayOnShow() {
	trayMu.RLock()
	fn := trayCB.onShow
	trayMu.RUnlock()
	if fn != nil {
		go fn()
	}
}

//export pdTrayOnRescan
func pdTrayOnRescan() {
	trayMu.RLock()
	fn := trayCB.onRescan
	trayMu.RUnlock()
	if fn != nil {
		go fn()
	}
}

//export pdTrayOnOpenWeb
func pdTrayOnOpenWeb() {
	trayMu.RLock()
	fn := trayCB.onOpenWeb
	trayMu.RUnlock()
	if fn != nil {
		go fn()
	}
}

//export pdTrayOnQuit
func pdTrayOnQuit() {
	trayMu.RLock()
	fn := trayCB.onQuit
	trayMu.RUnlock()
	if fn != nil {
		go fn()
	}
}

func startTray(iconPNG []byte, endpoint string, cb trayCallbacks) {
	trayMu.Lock()
	trayCB = cb
	trayMu.Unlock()

	cStatus := C.CString("运行中 · " + endpoint)
	defer C.free(unsafe.Pointer(cStatus))

	var ptr unsafe.Pointer
	if len(iconPNG) > 0 {
		ptr = unsafe.Pointer(&iconPNG[0])
	}
	C.pdTrayStart(ptr, C.int(len(iconPNG)), cStatus)
}

func stopTray() {
	C.pdTrayStop()
}
