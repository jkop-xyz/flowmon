package clickhouse

import (
	"context"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowdata/flowdatatest"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

var ctx = context.Background()

func open(t testing.TB, v storeengine.Values) *Store {
	t.Helper()
	s, err := Open(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// ClickHouse passes the suite every Flow Data engine must pass, except the cases that need
// reads, which later tickets add. Each of their lines goes when its ticket lands.
func TestConformance(t *testing.T) {
	flowdatatest.RunWith(t, func(t *testing.T) flowdata.Store { return open(t, clickhousetest.NewDatabase(t)) }, flowdatatest.Skips{
		"interfaces": "needs the Interface Counter and SNMP reads (#233)",
		"health":     "needs the Device Health reads (#233)",

		"days/DaysMoveBetweenEngines":                       "compares what every screen answers, including #233's",
		"days/MoveCarriesOwnersFirstSeenSNMPHoursAndMarker": "reads SNMP hours (#233)",
		"days/ImportSetMergesAndIsRepeatable":               "reads SNMP hours (#233)",
		"edge/AnEmptyEngineAnswersEmpty":                    "reads Interface Counters and Device Health (#233)",
	})
}
