//go:build !unix

package migration

import "os"

// Do not infer access control from POSIX permission bits on other platforms.
const readFlags = os.O_RDONLY

func private(os.FileInfo) bool { return false }
