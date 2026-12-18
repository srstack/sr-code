package cli

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestLegacyAlias(t *testing.T) {
	for _, name := range []string{"disable-usher-tools", "disable-srcode-tools"} {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		var out bytes.Buffer
		fs.SetOutput(&out)
		disabled := fs.Bool("disable-srcode-tools", false, "disable built-in tools")
		value := fs.String("args", "", "agent arguments")
		LegacyAlias(fs, "disable-usher-tools", "disable-srcode-tools")
		if err := fs.Parse([]string{"--args", "--disable-usher-tools", "--" + name}); err != nil || !*disabled || *value != "--disable-usher-tools" {
			t.Fatalf("%s: disabled=%v value=%q err=%v", name, *disabled, *value, err)
		}
		fs.Usage()
		if strings.Contains(out.String(), "usher") || !strings.Contains(out.String(), "-disable-srcode-tools") {
			t.Fatal(out.String())
		}
	}
}
