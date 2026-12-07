// Command pr-herdr watches GitHub PRs and notifies or prompts herdr panes.
package main

import (
	"os"

	"github.com/sbouchardet/pr-herdr/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:])) }
