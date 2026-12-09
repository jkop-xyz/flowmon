// Package flowdatatest is the test suite every flowdata.Store engine must pass. An engine
// is done when its package test calls Run and it passes. The suite loads small data sets
// through the write path and checks what the operations answer.
//
// The expected answers are written by hand from the shape of each data set, with the
// working next to them, or derived in plain Go from the same rows where a hand count would
// only be a transcription (the cases that say so). None is recorded from an engine's own
// output: an engine that disagrees with one is wrong until shown otherwise. Where the
// interface leaves an order open, the suite asks for what callers need, such as a
// deterministic order for ties and pages that neither overlap nor skip, and says so in
// the case.
//
// Every case starts on an empty engine from NewEngine and reads and writes only through
// flowdata.Store. State (Devices, merges, interface numbers) is passed in as the
// parameters the interface takes, as the application's callers do.
package flowdatatest

import (
	"context"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// NewEngine returns an empty engine for one test, and closes it when the test ends. A case
// that needs a second engine (moving days between engines) calls it again.
type NewEngine func(t *testing.T) flowdata.Store

// Run runs the suite.
func Run(t *testing.T, newEngine NewEngine) {
	for _, group := range [][]testCase{
		flowCases, bandwidthCases, topCases, hostCases, remoteCases, domainCases, dnsCases,
		interfaceCases, healthCases, seenCases, searchCases, dayCases, edgeCases,
	} {
		for _, c := range group {
			t.Run(c.name, func(t *testing.T) { c.fn(t, newEngine) })
		}
	}
}

type testCase struct {
	name string
	fn   func(*testing.T, NewEngine)
}

var ctx = context.Background()
