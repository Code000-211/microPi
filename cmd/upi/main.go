package main

import (
	"os"

	_ "github.com/MichaelKinsy/PiG/ai/all"
	"github.com/MichaelKinsy/PiG/coding/cli"
	_ "github.com/MichaelKinsy/PiG/coding/extension/host/lispcell" // builds Lisp extensions, which an embedding program of the extension host does not
	"github.com/MichaelKinsy/PiG/coding/micropiext"
)

func main() {
	// µPi: register native built-in subagents & workflows extensions (disableable via -builtin:* / --no-extensions).
	cli.Main(os.Args[1:], &cli.MainOptions{
		ExtensionFactories: micropiext.BuiltInExtensions(),
	})
}
