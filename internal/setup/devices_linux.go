//go:build linux

package setup

import (
	"github.com/warthog618/go-gpiocdev"
)

func systemChips() []Chip {
	var out []Chip
	for _, name := range gpiocdev.Chips() {
		c, err := gpiocdev.NewChip(name)
		if err != nil {
			continue
		}
		out = append(out, Chip{Name: c.Name, Label: c.Label, Lines: c.Lines()})
		c.Close()
	}
	return out
}

// systemLines hanya membaca info line; tidak ada pin yang diminta atau diubah.
func systemLines(chip string) ([]Line, error) {
	c, err := gpiocdev.NewChip(chip)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	out := make([]Line, 0, c.Lines())
	for i := 0; i < c.Lines(); i++ {
		li, err := c.LineInfo(i)
		if err != nil {
			return nil, err
		}
		out = append(out, Line{Offset: i, Name: li.Name, Used: li.Used, Consumer: li.Consumer})
	}
	return out, nil
}
