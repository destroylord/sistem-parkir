//go:build linux

package perangkat

import (
	"fmt"
	"time"

	"github.com/warthog618/go-gpiocdev"
)

// Pin adalah satu pin GPIO: nama chip (misalnya "gpiochip1") dan nomor line.
// Nomor pin Orange Pi 4 Pro perlu dicek di unit asli dengan perintah gpioinfo.
type Pin struct {
	Chip   string `json:"chip"`
	Offset int    `json:"offset"`
}

// Valid bernilai true jika pin diisi.
func (p Pin) Valid() bool { return p.Chip != "" }

// RelayGate mengendalikan barrier gate lewat relay dengan optocoupler.
// Barrier gate menerima pulsa singkat pada input dry contact "buka" dan
// (jika ada) "tutup".
//
// Belum diuji dengan board dan palang asli.
type RelayGate struct {
	open, close *gpiocdev.Line
	pulse       time.Duration
}

// NewRelayGate membuka pin relay. closePin boleh kosong jika palang
// menutup sendiri lewat loop detector-nya.
func NewRelayGate(openPin, closePin Pin, pulse time.Duration, activeLow bool) (*RelayGate, error) {
	if pulse <= 0 {
		pulse = 500 * time.Millisecond
	}
	opts := []gpiocdev.LineReqOption{gpiocdev.AsOutput(0), gpiocdev.WithConsumer("parkir-palang")}
	if activeLow {
		opts = append(opts, gpiocdev.AsActiveLow)
	}
	g := &RelayGate{pulse: pulse}
	var err error
	g.open, err = gpiocdev.RequestLine(openPin.Chip, openPin.Offset, opts...)
	if err != nil {
		return nil, fmt.Errorf("pin buka palang: %w", err)
	}
	if closePin.Valid() {
		g.close, err = gpiocdev.RequestLine(closePin.Chip, closePin.Offset, opts...)
		if err != nil {
			g.open.Close()
			return nil, fmt.Errorf("pin tutup palang: %w", err)
		}
	}
	return g, nil
}

func (g *RelayGate) pulseLine(l *gpiocdev.Line) error {
	if err := l.SetValue(1); err != nil {
		return err
	}
	time.Sleep(g.pulse)
	return l.SetValue(0)
}

func (g *RelayGate) Open() error { return g.pulseLine(g.open) }

func (g *RelayGate) Close() error {
	if g.close == nil {
		return nil
	}
	return g.pulseLine(g.close)
}

// WatchInput memantau satu pin masukan (sensor atau tombol) dan memanggil fn
// dengan nilai aktif (true) atau tidak aktif (false).
func WatchInput(p Pin, activeLow bool, debounce time.Duration, fn func(active bool)) (func(), error) {
	opts := []gpiocdev.LineReqOption{
		gpiocdev.AsInput, gpiocdev.WithBothEdges, gpiocdev.WithConsumer("parkir-sensor"),
		gpiocdev.WithEventHandler(func(e gpiocdev.LineEvent) {
			fn(e.Type == gpiocdev.LineEventRisingEdge)
		}),
	}
	if activeLow {
		opts = append(opts, gpiocdev.AsActiveLow, gpiocdev.WithPullUp)
	}
	if debounce > 0 {
		opts = append(opts, gpiocdev.WithDebounce(debounce))
	}
	l, err := gpiocdev.RequestLine(p.Chip, p.Offset, opts...)
	if err != nil {
		return nil, fmt.Errorf("pin %s/%d: %w", p.Chip, p.Offset, err)
	}
	return func() { l.Close() }, nil
}
