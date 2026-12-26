//go:build !unix

package agent

import "os"

func matchDirOwnerIfRoot(_ string, _ *os.File) error { return nil }
