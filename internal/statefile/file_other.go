//go:build !unix

package statefile

import "os"

const openFlags = 0

// POSIX mode bits do not describe Windows ACLs.
func private(os.FileInfo) bool { return true }

func protectedDir(os.FileInfo) bool { return true }
