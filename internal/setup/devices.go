package setup

import (
	"path/filepath"
	"sort"
)

// Chip adalah satu chip GPIO yang ditemukan di board.
type Chip struct {
	Name  string // misalnya gpiochip1
	Label string // nama dari driver, misalnya rockchip-gpio
	Lines int
}

// Line adalah satu line GPIO.
type Line struct {
	Offset   int
	Name     string
	Used     bool
	Consumer string
}

// Devices mencari perangkat di board. Versi asli membaca /dev; tes
// memakai versi palsu.
type Devices interface {
	Chips() []Chip
	Lines(chip string) ([]Line, error)
	// Files mengembalikan berkas perangkat yang cocok dengan pola glob.
	Files(patterns ...string) []string
}

// Pola berkas perangkat yang dicari wizard.
var (
	serialPatterns  = []string{"/dev/serial/by-id/*", "/dev/ttyACM*", "/dev/ttyUSB*"}
	printerPatterns = []string{"/dev/usb/lp*"}
)

// SystemDevices membaca perangkat yang benar-benar terpasang.
type SystemDevices struct{}

func (SystemDevices) Files(patterns ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range patterns {
		m, _ := filepath.Glob(p)
		sort.Strings(m)
		for _, f := range m {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

func (SystemDevices) Chips() []Chip { return systemChips() }

func (SystemDevices) Lines(chip string) ([]Line, error) { return systemLines(chip) }
