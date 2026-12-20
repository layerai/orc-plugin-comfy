package comfy

import (
	"math"
	"strconv"
	"strings"
)

// ColorName names a palette color in words, such as "dark blue" for
// #1B3A5C. Image models draw a hex code in the prompt as text, on a sign or
// a banner, so the prompt carries the name instead. A value that is not a
// hex color is kept as it is: a palette may already name its colors.
func ColorName(color string) string {
	r, g, b, ok := parseHex(color)
	if !ok {
		return strings.TrimSpace(color)
	}

	h, s, l := hsl(r, g, b)

	switch {
	case l >= 0.93:
		return "white"
	case l <= 0.1:
		return "black"
	case s < 0.12:
		switch {
		case l < 0.35:
			return "dark gray"
		case l > 0.7:
			return "light gray"
		default:
			return "gray"
		}
	}

	name := hueName(h)

	// Dark orange and amber read as brown.
	if l < 0.35 && (name == "orange" || name == "amber") {
		return "brown"
	}

	switch {
	case l < 0.3:
		return "dark " + name
	case l > 0.8:
		return "pale " + name
	case l > 0.65:
		return "light " + name
	case s < 0.3:
		return "muted " + name
	default:
		return name
	}
}

// PaletteWords is a palette in words, each name once: "dark blue, white
// and amber".
func PaletteWords(palette []string) string {
	var names []string
	seen := map[string]bool{}

	for _, c := range palette {
		n := ColorName(c)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}

	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func hueName(h float64) string {
	switch {
	case h < 15 || h >= 345:
		return "red"
	case h < 35:
		return "orange"
	case h < 50:
		return "amber"
	case h < 70:
		return "yellow"
	case h < 165:
		return "green"
	case h < 195:
		return "teal"
	case h < 255:
		return "blue"
	case h < 290:
		return "purple"
	default:
		return "pink"
	}
}

// parseHex reads #RGB or #RRGGBB, with or without the #.
func parseHex(s string) (r, g, b float64, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}

	if len(s) != 6 {
		return 0, 0, 0, false
	}

	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}

	return float64(v>>16&0xff) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255, true
}

// hsl returns hue in degrees, and saturation and lightness from 0 to 1.
func hsl(r, g, b float64) (h, s, l float64) {
	maxc := math.Max(r, math.Max(g, b))
	minc := math.Min(r, math.Min(g, b))
	l = (maxc + minc) / 2

	d := maxc - minc
	if d == 0 {
		return 0, 0, l
	}

	s = d / (1 - math.Abs(2*l-1))

	switch maxc {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}

	h *= 60
	if h < 0 {
		h += 360
	}

	return h, s, l
}
