// Regenerate worker/mapping/<class>.v1.json from the exact cached upstream commit.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"needsim/worker/engine"
	"needsim/worker/talents"
)

func main() {
	cache := flag.String("cache-dir", engine.DefaultCacheDir, "cache containing the pinned upstream source")
	output := flag.String("out", "worker/mapping", "mapping output directory")
	flag.Parse()
	lock, err := engine.Pinned()
	if err == nil {
		var source string
		source, err = filepath.Abs(filepath.Join(*cache, "forever", lock.Revision, "source"))
		for _, class := range talents.Classes {
			if err != nil {
				break
			}
			var data []byte
			if data, err = talents.Generate(source, lock.Revision, class); err == nil {
				err = os.WriteFile(filepath.Join(*output, class+".v1.json"), data, 0644)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
