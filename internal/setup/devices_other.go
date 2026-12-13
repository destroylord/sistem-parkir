//go:build !linux

package setup

import "errors"

func systemChips() []Chip { return nil }

func systemLines(chip string) ([]Line, error) {
	return nil, errors.New("GPIO hanya bisa dibaca di Linux (Orange Pi)")
}
