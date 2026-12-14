// SPDX-License-Identifier: MIT
package gui

import (
	"embed"
	"io/fs"
)

//go:embed assets/*
var rawAssets embed.FS

func Assets() fs.FS {
	sub, err := fs.Sub(rawAssets, "assets")
	if err != nil {
		return rawAssets
	}
	return sub
}
