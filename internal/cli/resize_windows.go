//go:build windows

package cli

import "github.com/7csc/nendo/internal/api"

// watchResize is a no-op on Windows, which has no SIGWINCH.
func watchResize(fd int, onResize func(*api.TerminalSize)) (stop func()) {
	return func() {}
}
