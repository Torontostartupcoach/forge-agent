// Package toolchain describes verified external runtime versions.
package toolchain

import (
	_ "embed"
	"strings"
)

//go:embed opencode.version
var openCodePin string

func OpenCodeVersion() string {
	return strings.TrimSpace(openCodePin)
}
