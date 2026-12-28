package seatify

import "time"

type managerClock interface {
	now() time.Time

	// The uptime also counts while the device sleeps, and a change of the clock of the device does not
	// move it.
	uptime() time.Duration
}

var processStart = time.Now()

type systemClock struct{}

// Go compares two times of one process with the monotonic clock, which does not show that the clock of
// the device was set back. Round removes the monotonic clock.
func (systemClock) now() time.Time {
	return time.Now().Round(0).UTC()
}

func (systemClock) uptime() time.Duration {
	return readUptime()
}
