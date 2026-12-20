// Package Theseus embeds the built frontend of the Theseus GUI (frontend/dist).
package theseus

import (
	"embed"
	"io/fs"
)

// frontend/dist is produced by `npm run build` (scripts/build-gui.sh); a
// .gitkeep keeps the embed pattern valid in a fresh checkout.
//
//go:embed all:frontend/dist
var frontendDist embed.FS

// FrontendAssets returns the built frontend, rooted at frontend/dist.
func FrontendAssets() fs.FS {
	sub, err := fs.Sub(frontendDist, "frontend/dist")
	if err != nil {
		panic(err) // the path is fixed at compile time
	}
	return sub
}
