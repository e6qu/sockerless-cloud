// Package tfplugincache serializes terraform init over a shared plugin cache.
//
// Terraform documents its plugin cache directory as not safe for concurrent
// use: two inits that fill it at once can leave one of them linking a
// provider the other is still unpacking, which fails init's checksum check.
package tfplugincache

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lock takes an exclusive lock on the plugin cache TF_PLUGIN_CACHE_DIR names,
// across processes and goroutines alike, and answers the function that
// releases it. Without a plugin cache every init fills its own working
// directory, so there is nothing to lock.
func Lock() (func(), error) {
	dir := os.Getenv("TF_PLUGIN_CACHE_DIR")
	if dir == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create the plugin cache %s: %w", dir, err)
	}
	f, err := os.OpenFile(filepath.Join(dir, ".init.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open the plugin cache lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock the plugin cache: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
