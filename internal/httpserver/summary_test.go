package httpserver

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/metrics"
)

// summaryOnly is a collector whose full status, with every Template, must not be asked for.
type summaryOnly struct {
	t  *testing.T
	st collector.Status
}

func (s summaryOnly) Status() collector.Status {
	s.t.Error("the full status, with every Template, was built")
	return s.st
}

func (s summaryOnly) Summary() collector.Status { return s.st }

func TestMetricsAndBannerDoNotListTemplates(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	opts := Options{Collector: summaryOnly{t, collectorWith(now, nil).st}, Now: func() time.Time { return now }, Metrics: &MetricsOptions{}}
	var b bytes.Buffer
	writeMetrics(context.Background(), metrics.NewWriter(&b), opts)
	if !bytes.Contains(b.Bytes(), []byte(`flowmon_exporter_datagrams_total{exporter="192.168.88.1",approval="approved"} 900`)) {
		t.Errorf("metrics:\n%s", b.String())
	}
	if h := collectionHealth(opts); h.ApprovedExporters != 1 {
		t.Errorf("banner %+v", h)
	}
}
