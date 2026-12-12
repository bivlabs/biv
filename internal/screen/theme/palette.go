// Code generated from Biv Option H design tokens (Pure White & Caramel Chestnut); DO NOT EDIT.
// Generated for internal/screen/theme; do not edit by hand.
package theme

type Color struct {
	Hex      string
	Xterm256 uint8
}

type Palette struct {
	Dim, Faint, Bar, Border, Accent, Ink    Color
	Info, Tool, OK, Warn, Bad               Color
	Sel, HitBg, HitFg, ChipFg, ChipBg, Band Color
	MarkDot, MarkShadow                     Color
	MarkRamp                                [9]Color
}

var DarkPalette = Palette{
	Dim:        Color{Hex: "#B8B4B0", Xterm256: 249},
	Faint:      Color{Hex: "#7D7975", Xterm256: 243},
	Bar:        Color{Hex: "#212124", Xterm256: 235},
	Border:     Color{Hex: "#3A3A40", Xterm256: 237},
	Accent:     Color{Hex: "#E0B698", Xterm256: 180},
	Ink:        Color{Hex: "#F5F4F2", Xterm256: 255},
	Info:       Color{Hex: "#8BB4D9", Xterm256: 110},
	Tool:       Color{Hex: "#6BC2B8", Xterm256: 79},
	OK:         Color{Hex: "#6BCE9C", Xterm256: 78},
	Warn:       Color{Hex: "#EBC05B", Xterm256: 179},
	Bad:        Color{Hex: "#F27D7D", Xterm256: 210},
	Sel:        Color{Hex: "#2F2621", Xterm256: 236},
	HitBg:      Color{Hex: "#4A372B", Xterm256: 52},
	HitFg:      Color{Hex: "#F5F4F2", Xterm256: 255},
	ChipFg:     Color{Hex: "#1C1714", Xterm256: 233},
	ChipBg:     Color{Hex: "#E0B698", Xterm256: 180},
	Band:       Color{Hex: "#212124", Xterm256: 235},
	MarkDot:    Color{Hex: "#FFFFFF", Xterm256: 231},
	MarkShadow: Color{Hex: "#524036", Xterm256: 238},
	MarkRamp: [9]Color{
		{Hex: "#F8E7D7", Xterm256: 224},
		{Hex: "#F2D6BE", Xterm256: 223},
		{Hex: "#EBC4A7", Xterm256: 216},
		{Hex: "#E0B698", Xterm256: 180},
		{Hex: "#E0B698", Xterm256: 180},
		{Hex: "#D2A382", Xterm256: 180},
		{Hex: "#C2906E", Xterm256: 173},
		{Hex: "#B07D5C", Xterm256: 137},
		{Hex: "#9C6B4C", Xterm256: 137},
	},
}

var LightPalette = Palette{
	Dim:        Color{Hex: "#595350", Xterm256: 240},
	Faint:      Color{Hex: "#8C8683", Xterm256: 245},
	Bar:        Color{Hex: "#F6F6F6", Xterm256: 255},
	Border:     Color{Hex: "#D8D4D0", Xterm256: 252},
	Accent:     Color{Hex: "#7A4F38", Xterm256: 95},
	Ink:        Color{Hex: "#221D1B", Xterm256: 234},
	Info:       Color{Hex: "#3F6280", Xterm256: 60},
	Tool:       Color{Hex: "#2D6E68", Xterm256: 30},
	OK:         Color{Hex: "#2A7A52", Xterm256: 29},
	Warn:       Color{Hex: "#9C5F0E", Xterm256: 130},
	Bad:        Color{Hex: "#C43B3B", Xterm256: 167},
	Sel:        Color{Hex: "#F4ECE6", Xterm256: 254},
	HitBg:      Color{Hex: "#EBDCD1", Xterm256: 224},
	HitFg:      Color{Hex: "#221D1B", Xterm256: 234},
	ChipFg:     Color{Hex: "#FFFFFF", Xterm256: 231},
	ChipBg:     Color{Hex: "#7A4F38", Xterm256: 95},
	Band:       Color{Hex: "#F6F6F6", Xterm256: 255},
	MarkDot:    Color{Hex: "#221D1B", Xterm256: 234},
	MarkShadow: Color{Hex: "#DDD3CC", Xterm256: 253},
	MarkRamp: [9]Color{
		{Hex: "#472B1C", Xterm256: 52},
		{Hex: "#573524", Xterm256: 52},
		{Hex: "#68412D", Xterm256: 95},
		{Hex: "#7A4F38", Xterm256: 95},
		{Hex: "#7A4F38", Xterm256: 95},
		{Hex: "#8C5D43", Xterm256: 95},
		{Hex: "#9C6B50", Xterm256: 137},
		{Hex: "#AA795D", Xterm256: 137},
		{Hex: "#B8886C", Xterm256: 137},
	},
}
