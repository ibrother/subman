//go:build unix

package agent

import (
	"os"
	"syscall"
)

// matchDirOwnerIfRoot preserves a non-root service directory owner (e.g. subman-agent:subman-agent)
// if an operator accidentally invokes `sudo subman-agent enroll` as root instead of `sudo -u subman-agent`.
func matchDirOwnerIfRoot(dir string, f *os.File) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if st.Uid == 0 && st.Gid == 0 {
		return nil
	}
	return f.Chown(int(st.Uid), int(st.Gid))
}
