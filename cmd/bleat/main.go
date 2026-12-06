// Command bleat is a distinct, git-native issue tracker: issues are
// tracked files under .issues/, and every derived value is computed on read.
package main

import (
	"os"

	"github.com/goatherdai/bleat/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], cli.DefaultEnv()))
}
