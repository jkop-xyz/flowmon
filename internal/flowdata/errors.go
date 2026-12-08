package flowdata

import (
	"errors"
)

// ErrInvalidRange is returned for a query whose time range is empty or too long.
var ErrInvalidRange = errors.New("flowdata: invalid time range")
