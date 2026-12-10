package flowdata

import (
	"errors"
	"fmt"
)

// ErrUnavailable is wrapped by every call on an Unavailable store.
var ErrUnavailable = errors.New("flowdata: the Flow Data engine can't be reached")

// Unavailable is the Store of Flow Data that could not be opened at start, which is an
// external engine that was down. Every call fails with the reason, so Flowmon keeps running
// and the pages say why they are empty; the Router is given the real engine once it opens.
type Unavailable struct{ err error }

// NewUnavailable returns a Store whose calls all fail because of cause.
func NewUnavailable(cause error) Unavailable {
	return Unavailable{err: fmt.Errorf("%w: %v", ErrUnavailable, cause)}
}

var _ Store = Unavailable{}
