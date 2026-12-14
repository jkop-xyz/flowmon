package flowdata

import (
	"time"
)

// HealthNow is a device's latest readings.
type HealthNow struct {
	At      time.Time          `json:"at"`
	Metrics map[string]float64 `json:"metrics"`
	// Boot is when the device last started, as far as polling knows.
	Boot *time.Time `json:"boot,omitempty"`
}

// HealthPoint is one bucket of a device's readings: each the mean over the bucket.
type HealthPoint struct {
	T       time.Time          `json:"t"`
	Metrics map[string]float64 `json:"metrics"`
}
