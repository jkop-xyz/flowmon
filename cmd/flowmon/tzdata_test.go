package main

import (
	"testing"
	"time"
)

// The runtime image has no zone database, so zone names must load from the binary.
func TestZonesLoadWithoutASystemZoneDatabase(t *testing.T) {
	t.Setenv("ZONEINFO", t.TempDir())
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatalf("Europe/Berlin: %v", err)
	}
	if _, off := time.Date(2025, 7, 1, 12, 0, 0, 0, loc).Zone(); off != 2*3600 {
		t.Errorf("offset = %d", off)
	}
}
