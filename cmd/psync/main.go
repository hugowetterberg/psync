// Command psync is the psync daemon and its command line. It is pure Go and
// builds with CGO_ENABLED=0; the desktop app is the separate psync-app.
package main

import (
	"context"
	"os"

	"github.com/hugowetterberg/psync/internal/cli"
)

func main() {
	os.Exit(cli.Main(context.Background(), os.Args, os.Stdout, os.Stderr))
}
