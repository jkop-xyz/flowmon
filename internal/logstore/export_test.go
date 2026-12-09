package logstore

import "time"

// SetTargetLimits shortens how long the new engine is given and left alone, and returns
// what restores them.
func SetTargetLimits(timeout, backoff time.Duration) (restore func()) {
	t, b := targetTimeout, targetBackoff
	targetTimeout, targetBackoff = timeout, backoff
	return func() { targetTimeout, targetBackoff = t, b }
}

// SetMaxBuffered lowers how many lines may wait for the new engine during a copy, and
// returns what restores it.
func SetMaxBuffered(n int) (restore func()) {
	old := maxBuffered
	maxBuffered = n
	return func() { maxBuffered = old }
}
