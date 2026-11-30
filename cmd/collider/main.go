// Command collider is the Memory Collider CLI.
package main

import (
	"os"

	"github.com/johnwangggg/memory-collider/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
