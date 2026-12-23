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
func Run(t *testing.T, newEngine NewEngine) { RunWith(t, newEngine, Skips{}) }

// Skips names the cases an engine doesn't pass yet, each with the reason (the ticket that
// adds what the case needs). A key is a group name ("flows", "top", ...) or a case name
// (as "days/DropDay"). A key that names nothing fails the run, so a skip can't outlive
// the case it skipped, and a finished ticket deletes its lines.
type Skips map[string]string

// groups is every case, by group.
var groups = []struct {
	name  string
	cases []testCase
}{
	{"flows", flowCases}, {"bandwidth", bandwidthCases}, {"kept", keptCases}, {"late", lateCases}, {"top", topCases}, {"hosts", hostCases}, {"devices", deviceCases}, {"remote", remoteCases},
	{"domains", domainCases}, {"dns", dnsCases}, {"interfaces", interfaceCases}, {"health", healthCases}, {"seen", seenCases},
	{"search", searchCases}, {"peers", peerCases}, {"days", dayCases}, {"edge", edgeCases}, {"write", writeCases},
}

// RunWith runs the suite, skipping what skips names.
func RunWith(t *testing.T, newEngine NewEngine, skips Skips) {
	used := map[string]bool{}
	for _, g := range groups {
		for _, c := range g.cases {
			name := g.name + "/" + c.name
			reason, skipped := skips[g.name]
			if r, ok := skips[name]; ok {
				reason, skipped = r, true
				used[name] = true
			}
			if skipped {
				used[g.name] = true
			}
			t.Run(name, func(t *testing.T) {
				if skipped {
					t.Skip(reason)
				}
				c.fn(t, newEngine)
			})
		}
	}
	for k := range skips {
		if !used[k] {
			t.Errorf("skip %q names no case", k)
		}
	}
}

type testCase struct {
	name string
	fn   func(*testing.T, NewEngine)
}

var ctx = context.Background()
