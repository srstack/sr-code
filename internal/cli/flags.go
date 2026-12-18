// Package cli contains flag handling shared by SR Code and its plugins.
package cli

import (
	"flag"
	"fmt"
)

// LegacyAlias accepts an old spelling in service files without advertising
// it in --help. Both spellings use the same Value and normal flag parsing.
func LegacyAlias(fs *flag.FlagSet, old, current string) {
	fs.Var(fs.Lookup(current).Value, old, "")
	fs.Usage = func() {
		visible := flag.NewFlagSet(fs.Name(), flag.ContinueOnError)
		visible.SetOutput(fs.Output())
		fs.VisitAll(func(f *flag.Flag) {
			if f.Name != old {
				visible.Var(f.Value, f.Name, f.Usage)
				visible.Lookup(f.Name).DefValue = f.DefValue
			}
		})
		fmt.Fprintf(fs.Output(), "Usage of %s:\n", fs.Name())
		visible.PrintDefaults()
	}
}
