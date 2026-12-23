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

// SetSettleWait shortens how long an unsettled batch keeps a move from switching.
func SetSettleWait(d time.Duration) (restore func()) {
	old := settleWait
	settleWait = d
	return func() { settleWait = old }
}

// SetSlowTry shortens how long a try may run before Stats reports it.
func SetSlowTry(d time.Duration) (restore func()) {
	old := slowTry
	slowTry = d
	return func() { slowTry = old }
}

// SetRetryLimits shortens the waits between tries of a failing engine and how long a
// closing Queue goes on trying, and returns what restores them.
func SetRetryLimits(first, most, closing time.Duration) (restore func()) {
	f, m, c := retryFirst, retryMost, closeRetry
	retryFirst, retryMost, closeRetry = first, most, closing
	return func() { retryFirst, retryMost, closeRetry = f, m, c }
}
