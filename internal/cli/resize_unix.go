//go:build !windows

package cli

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/7csc/nendo/internal/api"
)

// watchResize calls onResize with the new size of the terminal fd whenever
// it changes, until the returned function is called.
func watchResize(fd int, onResize func(*api.TerminalSize)) (stop func()) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-sigCh:
				if size := terminalSize(fd); size != nil {
					onResize(size)
				}
			case <-done:
				return
			}
		}
	}()

	return func() {
		signal.Stop(sigCh)
		close(done)
	}
}
