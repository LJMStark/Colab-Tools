//go:build !windows

package vault

import "os"

func EnsurePrivateDir(dir string) error { return os.MkdirAll(dir, 0700) }
