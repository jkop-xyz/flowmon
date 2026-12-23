//go:build !linux

package flowdata

import (
	"math"
	"os"
)

// diskFree can't be told here.
func diskFree(*os.File) int64 { return math.MaxInt64 }
