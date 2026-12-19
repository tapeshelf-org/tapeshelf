package label

import "fmt"

// Colour is the colour of a collection on its labels, by its name in the palette.
// The catalog and the API have the same names, so never rename or remove one.
type Colour string

// palette is the only place that says what the colours look like. All of them
// are so dark that white text can be read on them, also when a printer without
// colours turns them into greys. The first four are from the mockup of the
// labels, with a darker orange. A new collection gets the first one that is free.
var palette = []struct {
	name Colour
	rgb  uint32
}{
	{"magenta", 0xA23C7A},
	{"blue", 0x1E5FC2},
	{"orange", 0xB45309},
	{"violet", 0x4B3FA8},
	{"green", 0x3F7D1E},
	{"teal", 0x0B7285},
	{"red", 0xB91C1C},
	{"gray", 0x52575F},
}

// Colours returns the names of the palette, in the order in which collections get
// them.
func Colours() []Colour {
	names := make([]Colour, len(palette))
	for i, p := range palette {
		names[i] = p.name
	}
	return names
}

// rgb returns red, green and blue. A name that is not in the palette is black.
func (c Colour) rgb() (r, g, b uint8) {
	for _, p := range palette {
		if p.name == c {
			return uint8(p.rgb >> 16), uint8(p.rgb >> 8), uint8(p.rgb)
		}
	}
	return 0, 0, 0
}

// Hex returns the colour as it is written in SVG and CSS, such as "#a23c7a".
func (c Colour) Hex() string {
	r, g, b := c.rgb()
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}
