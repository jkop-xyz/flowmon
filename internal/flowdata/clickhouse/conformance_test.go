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
		"flows":          "needs the Flow reads (#229)",
		"bandwidth":      "needs Bandwidth (#230)",
		"top":            "needs Top (#230)",
		"hosts/UsageNow": "needs UsageNow (#230)",
		"hosts/UsageNowGroupsMACLessTrafficByPrefix": "needs UsageNow (#230)",
		"hosts/DNSServersAndUses":                    "needs the DNS reads (#231)",
		"remote/TopRemoteIPsFromRawFlowsAndLists":    "needs the Flow and Top reads (#229, #230)",
		"domains":                                         "needs the Domain reads and Domain Attribution (#231)",
		"dns/LatestDNSIsPerSourceWithTies":                "needs LatestDNS (#231)",
		"dns/DNSSummary":                                  "needs DNSSummary (#231)",
		"dns/DNSSummaryTiesAreOrderedByName":              "needs DNSSummary (#231)",
		"dns/DNSSummaryChartCountsEveryQuery":             "needs DNSSummary (#231)",
		"dns/DNSSummaryChartKeepsLateLookupsInTheirPoint": "needs DNSSummary (#231)",
		"interfaces":                                      "needs the Interface Counter and SNMP reads (#233)",
		"health":                                          "needs the Device Health reads (#233)",
		"seen":                                            "needs the first-seen reads (#234)",
		"search":                                          "needs the search reads (#234)",

		"days/DaysMoveBetweenEngines":                       "compares what every screen answers (#229-#234)",
		"days/MoveCarriesOwnersFirstSeenSNMPHoursAndMarker": "reads first-seen records and SNMP hours (#233, #234)",
		"days/ImportSetMergesAndIsRepeatable":               "reads first-seen records and SNMP hours (#233, #234)",
		"days/DropDay":                                      "reads Flows and Top (#229, #230)",
		"edge/AnEmptyEngineAnswersEmpty":                    "every read (#229-#234)",
		"edge/PortsAndProtocolsAtTheirLimits":               "reads Top and Flows (#229, #230)",
		"edge/TimesInOtherZonesAreTheSameInstants":          "reads Flows and Top (#229, #230)",
	})
}
