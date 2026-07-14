// Command knight is the Knight autonomous coding agent binary: watch-mode
// engine + TUI, one-shot runs, and management commands.
package main

import (
	"os"

	"github.com/prnsh/knight/internal/cli"
	"github.com/prnsh/knight/internal/version"
)

func main() {
	os.Exit(cli.Execute(version.Version))
}
