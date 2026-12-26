// Package web serves only the compiled bundle, never source or credentials.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:static
var assets embed.FS

func Bundle() fs.FS {
	bundle, err := fs.Sub(assets, "static/dist")
	if err != nil {
		panic(err)
	}
	return bundle
}
