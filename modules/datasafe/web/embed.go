// Package web exposes the DataSafe SPA embedded by the unified jm binary.
package web

import "embed"

//go:embed dist
var Assets embed.FS
