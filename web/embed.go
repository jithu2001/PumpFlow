package web

import "embed"

// Assets contains the compiled frontend.
//
//go:embed all:dist
var Assets embed.FS
