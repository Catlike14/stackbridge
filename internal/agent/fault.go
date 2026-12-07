package agent

import "sync/atomic"

// FaultMode is a failure injected in place of the real provider call.
type FaultMode string

// Fault modes.
const (
	NoFault      FaultMode = ""
	FaultError   FaultMode = "error"
	FaultTimeout FaultMode = "timeout"
	FaultGarbage FaultMode = "garbage"
)

// FaultSwitch holds the active fault mode. It is safe for concurrent use and
// all methods accept a nil receiver (meaning no fault).
type FaultSwitch struct {
	mode atomic.Value // FaultMode
}

// Set changes the active fault mode.
func (f *FaultSwitch) Set(m FaultMode) {
	if f == nil {
		return
	}
	f.mode.Store(m)
}

// Mode returns the active fault mode.
func (f *FaultSwitch) Mode() FaultMode {
	if f == nil {
		return NoFault
	}
	m, _ := f.mode.Load().(FaultMode)
	return m
}
