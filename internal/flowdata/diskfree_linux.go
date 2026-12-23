package flowdata

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// diskFree is how many bytes the disk f is on has free, or more than any disk has when it
// can't be told.
func diskFree(f *os.File) int64 {
	var st unix.Statfs_t
	if unix.Fstatfs(int(f.Fd()), &st) != nil {
		return math.MaxInt64
	}
	return int64(st.Bavail) * st.Bsize
}
