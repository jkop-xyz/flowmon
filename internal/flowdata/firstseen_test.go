package flowdata

import (
	"fmt"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

// What an engine is asked for grows with the MACs plus the observations, not with their
// product: a Device can have hundreds of merged MACs.
func TestTheUnseenQuestionStaysSmallWithManyMergedMACs(t *testing.T) {
	phone := flow.MAC{0x3c, 0x5a, 0xb4, 0, 0, 0x44}
	devs := Devices{Merged: map[flow.MAC]flow.MAC{}}
	for m := range 200 {
		devs.Merged[flow.MAC{2, 0, 0, 0, 0, byte(m)}] = phone
	}
	var obs []Seen
	for mac := range devs.Merged {
		for v := range 100 {
			obs = append(obs, Seen{MAC: mac.String(), Dimension: SeenDomain, Value: fmt.Sprintf("d%d.example", v)})
		}
	}
	u := NewUnseen(obs, devs)
	if len(u.MACs) != 201 || len(u.Values) != 100 {
		t.Errorf("asks for %d MACs and %d values, want 201 and 100, each once", len(u.MACs), len(u.Values))
	}
}
