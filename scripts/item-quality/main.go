// Regenerate worker/items/quality.v1.json, the item quality table, from the exact cached upstream commit.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"needsim/worker/engine"
	"needsim/worker/items"
)

func main() {
	cache := flag.String("cache-dir", engine.DefaultCacheDir, "cache containing the pinned upstream source")
	output := flag.String("out", filepath.Join("worker", "items", "quality.v1.json"), "table output file")
	flag.Parse()
	lock, err := engine.Pinned()
	if err == nil {
		var source string
		if source, err = filepath.Abs(filepath.Join(*cache, "forever", lock.Revision, "source")); err == nil {
			var data []byte
			if data, err = items.Generate(source, lock.Revision); err == nil {
				err = os.WriteFile(*output, data, 0644)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
