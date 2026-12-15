// SPDX-License-Identifier: MIT
//go:build darwin

package desktop

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework UniformTypeIdentifiers

#include <stdlib.h>
void pdTrayStart(
    const void *iconBytes,
    int iconLen,
    const char *statusText,
    const char *openWindowText,
    const char *rescanText,
    const char *openEditorText,
    const char *quitText);
void pdTrayUpdateLabels(
    const char *statusText,
    const char *openWindowText,
    const char *rescanText,
    const char *openEditorText,
    const char *quitText);
void pdTrayStop(void);
*/
import "C"

import (
	"sync"
	"unsafe"

	"github.com/Utteria/photodew-agent/internal/i18n"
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

func startTray(iconPNG []byte, endpoint string, labels i18n.TrayStrings, cb trayCallbacks) {
	trayMu.Lock()
	trayCB = cb
	trayMu.Unlock()

	cStatus := C.CString(labels.RunningPrefix + " · " + endpoint)
	cOpenWin := C.CString(labels.OpenWindow)
	cRescan := C.CString(labels.RescanFonts)
	cOpenEd := C.CString(labels.OpenEditor)
	cQuit := C.CString(labels.Quit)
	defer C.free(unsafe.Pointer(cStatus))
	defer C.free(unsafe.Pointer(cOpenWin))
	defer C.free(unsafe.Pointer(cRescan))
	defer C.free(unsafe.Pointer(cOpenEd))
	defer C.free(unsafe.Pointer(cQuit))

	var ptr unsafe.Pointer
	if len(iconPNG) > 0 {
		ptr = unsafe.Pointer(&iconPNG[0])
	}
	C.pdTrayStart(ptr, C.int(len(iconPNG)), cStatus, cOpenWin, cRescan, cOpenEd, cQuit)
}

func updateTrayLabels(endpoint string, labels i18n.TrayStrings) {
	cStatus := C.CString(labels.RunningPrefix + " · " + endpoint)
	cOpenWin := C.CString(labels.OpenWindow)
	cRescan := C.CString(labels.RescanFonts)
	cOpenEd := C.CString(labels.OpenEditor)
	cQuit := C.CString(labels.Quit)
	defer C.free(unsafe.Pointer(cStatus))
	defer C.free(unsafe.Pointer(cOpenWin))
	defer C.free(unsafe.Pointer(cRescan))
	defer C.free(unsafe.Pointer(cOpenEd))
	defer C.free(unsafe.Pointer(cQuit))

	C.pdTrayUpdateLabels(cStatus, cOpenWin, cRescan, cOpenEd, cQuit)
}

func stopTray() {
	C.pdTrayStop()
}
