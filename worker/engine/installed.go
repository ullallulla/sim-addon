package engine

import (
	"context"
	"fmt"
	"runtime"
	"strings"
)

// Installed verifies a native cached artifact without building or downloading.
func Installed(ctx context.Context, options BuildOptions) (*Manifest, error) {
	if options.Target == "" {
		options.Target = runtime.GOOS + "/" + runtime.GOARCH
	}
	if options.Target != runtime.GOOS+"/"+runtime.GOARCH {
		return nil, fmt.Errorf("worker target must match the native platform %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	lock, err := Pinned()
	if err != nil {
		return nil, err
	}
	p, err := buildPaths(options, lock)
	if err != nil {
		return nil, err
	}
	manifest, err := readManifest(p, lock, options.Target)
	if err != nil {
		return nil, err
	}
	if err := verifyInputs(p.source, lock); err != nil {
		return nil, err
	}
	version, err := capture(ctx, p.source, buildEnv(p.cache, runtime.GOOS, runtime.GOARCH), p.binary, "version")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(version) != lock.Revision {
		return nil, fmt.Errorf("worker version does not match the pinned revision")
	}
	if manifest.BulkBinaryPath != "" {
		bulkVersion, err := capture(ctx, p.source, buildEnv(p.cache, runtime.GOOS, runtime.GOARCH), manifest.BulkBinaryPath, "version")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(bulkVersion) != lock.Revision {
			return nil, fmt.Errorf("bulk simulator version does not match the pinned revision")
		}
	}
	return manifest, nil
}
