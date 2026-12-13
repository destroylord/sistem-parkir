//go:build !linux

package perangkat

import (
	"errors"
	"time"
)

// Pin adalah satu pin GPIO. Di luar Linux hanya mode simulasi yang bisa dipakai.
type Pin struct {
	Chip   string `json:"chip"`
	Offset int    `json:"offset"`
}

func (p Pin) Valid() bool { return p.Chip != "" }

var errNoGPIO = errors.New("GPIO hanya tersedia di Linux (Orange Pi); pakai mode sim")

type RelayGate struct{}

func NewRelayGate(openPin, closePin Pin, pulse time.Duration, activeLow bool) (*RelayGate, error) {
	return nil, errNoGPIO
}
func (g *RelayGate) Open() error  { return errNoGPIO }
func (g *RelayGate) Close() error { return errNoGPIO }

func WatchInput(p Pin, activeLow bool, debounce time.Duration, fn func(active bool)) (func(), error) {
	return nil, errNoGPIO
}
