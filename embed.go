// Package jm exposes assets embedded by the unified proxy/control-plane binary.
package jm

import "embed"

//go:embed datasafe-spa
var DataSafeSPA embed.FS
