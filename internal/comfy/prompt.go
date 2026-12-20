package comfy

import (
	"strings"
)

// ComposePrompt is the text a workflow is prompted with: the asset's prompt,
// then what its inputs add. Entities add their prompt, and brands their
// palette as color names, since a model draws a hex code as text; copy and feed values add their text, quoted, for the image to
// show. Parts are joined into sentences, each once.
func ComposePrompt(req Request) string {
	var parts []string
	seen := map[string]bool{}
	add := func(part string) {
		part = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(part), "."))
		if part == "" || seen[strings.ToLower(part)] {
			return
		}
		seen[strings.ToLower(part)] = true
		parts = append(parts, part)
	}

	add(req.Prompt)

	for _, in := range req.Inputs {
		switch in.Kind {
		case "entity":
			add(in.Prompt)
			if colors := PaletteWords(in.Palette); colors != "" {
				add("a " + colors + " color scheme")
			}
		case "copy", "feed":
			if text := strings.TrimSpace(in.Text); text != "" {
				add(`the text "` + text + `"`)
			}
		}
	}

	if len(parts) == 0 {
		return ""
	}

	return strings.Join(parts, ". ")
}
