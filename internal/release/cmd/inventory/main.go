package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/bivlabs/biv/internal/release"
)

func main() {
	dir := flag.String("dir", "", "local release directory")
	team := flag.String("team", "", "expected signing team ID")
	complete := flag.Bool("complete", false, "require every release input, each a release, before emitting the inventory")
	flag.Parse()
	if *dir == "" || *team == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	inv, err := release.Inspect(ctx, *dir, *team, release.MacInspector{})
	if err == nil && *complete {
		err = release.Complete(inv)
	}
	if err == nil {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(inv)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
