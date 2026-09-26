package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/7csc/nendo/internal/cli"
)

func main() {
	if err := cli.RootCmd.Execute(); err != nil {
		var exitErr *cli.ExitCodeError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.Code)
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
