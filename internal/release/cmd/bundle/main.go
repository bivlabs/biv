package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/bivlabs/biv/internal/release"
)

func main() {
	var o release.Options
	flag.StringVar(&o.From, "from", "", "folder holding one folder per CPU with the signed programs")
	flag.StringVar(&o.Dir, "dir", "", "new release folder")
	flag.StringVar(&o.Installer, "installer", "", "pinned installer to write, outside the release folder")
	flag.StringVar(&o.Script, "script", "", "installer template (install.sh)")
	flag.StringVar(&o.Team, "team", "", "expected signing team ID")
	flag.BoolVar(&o.Notarized, "notarized", false, "record that Apple accepted these programs for notarization")
	flag.Parse()
	if o.From == "" || o.Dir == "" || o.Installer == "" || o.Script == "" || o.Team == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, err := release.Assemble(ctx, o, release.MacInspector{}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
