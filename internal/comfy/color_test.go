package comfy

import "testing"

func TestColorName(t *testing.T) {
	for color, want := range map[string]string{
		// The starters' brand palettes.
		"#1B3A5C": "dark blue",
		"#E8F1F8": "white",
		"#F2B33D": "amber",
		"#2B4F7A": "blue",
		"#FDF6E9": "white",

		"#000000":    "black",
		"#808080":    "gray",
		"#333":       "dark gray",
		"#cccccc":    "light gray",
		"#FF0000":    "red",
		"ff8800":     "orange",
		"#FFE600":    "yellow",
		"#2E8B57":    "green",
		"#008080":    "dark teal",
		"#7B2FBE":    "purple",
		"#FF69B4":    "light pink",
		"#5C3A1B":    "brown",
		"#D6E4F5":    "pale blue",
		"#6B7A8F":    "muted blue",
		"forest":     "forest",
		" #12345 ":   "#12345",
		"#GGGGGG":    "#GGGGGG",
		"warm brick": "warm brick",
	} {
		if got := ColorName(color); got != want {
			t.Errorf("ColorName(%q) = %q, want %q", color, got, want)
		}
	}
}

func TestPaletteWords(t *testing.T) {
	for _, c := range []struct {
		palette []string
		want    string
	}{
		{nil, ""},
		{[]string{"#F2B33D"}, "amber"},
		{[]string{"#1B3A5C", "#F2B33D"}, "dark blue and amber"},
		{[]string{"#1B3A5C", "#E8F1F8", "#F2B33D"}, "dark blue, white and amber"},
		{[]string{"#2B4F7A", "#F2B33D", "#FDF6E9", "#FFFFFF"}, "blue, amber and white"},
	} {
		if got := PaletteWords(c.palette); got != c.want {
			t.Errorf("PaletteWords(%q) = %q, want %q", c.palette, got, c.want)
		}
	}
}
