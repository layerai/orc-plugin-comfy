package comfy

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func png(ref string) File { return File{Ref: ref, Size: 10, MediaType: "image/png"} }

// yetiRequest is key art made from a character with two views and a brand
// with an SVG logo, which ComfyUI cannot load.
func yetiRequest() Request {
	return Request{
		Node:   "asset.key_art",
		Recipe: "image.key_art",
		Prompt: "the yeti at the festival gate",
		Inputs: []Input{
			{Node: "entity.frostfall", Kind: "entity", EntityType: "brand", Palette: []string{"#1B3A5C", "#F2B33D"},
				Refs: []string{"sha256:logo"}, Files: []File{{Ref: "sha256:logo", MediaType: "image/svg+xml"}}},
			{Node: "entity.yeti", Kind: "entity", EntityType: "character", Prompt: "a white yeti with two curled horns",
				Views: map[string]string{"back": "sha256:back", "front": "sha256:front"}, Files: []File{png("sha256:back"), png("sha256:front")}},
		},
	}
}

func TestChoosePicksTheWorkflowFromTheRecipeAndInputs(t *testing.T) {
	cases := map[string]struct {
		req    Request
		want   string
		images []string
	}{
		"image with references edits them, front first": {yetiRequest(), "edit", []string{"sha256:front", "sha256:back"}},
		"image without references":                      {Request{Node: "asset.bg", Recipe: "image.background", Prompt: "snow"}, "text_to_image", nil},
		"the upstream asset comes before entities": {
			Request{Node: "asset.clip", Recipe: "video.image_to_video", Inputs: []Input{
				{Node: "entity.yeti", Kind: "entity", Refs: []string{"sha256:yeti"}, Files: []File{png("sha256:yeti")}},
				{Node: "asset.key_art", Kind: "asset", Refs: []string{"sha256:art"}, Files: []File{png("sha256:art")}},
			}},
			"image_to_video", []string{"sha256:art"},
		},
		"text to video takes no image": {Request{Node: "asset.clip", Recipe: "video.text_to_video"}, "text_to_video", nil},
		"an annotation picks another workflow": {
			func() Request {
				r := yetiRequest()
				r.Annotations = map[string]string{"comfy.org/workflow": "image_to_image"}
				return r
			}(),
			"image_to_image", []string{"sha256:front"},
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w, images, err := Choose(c.req)
			if err != nil {
				t.Fatal(err)
			}
			if w.Name != c.want {
				t.Errorf("workflow = %s, want %s", w.Name, c.want)
			}
			var refs []string
			for _, img := range images {
				refs = append(refs, img.Ref)
			}
			if !reflect.DeepEqual(refs, c.images) {
				t.Errorf("images = %v, want %v", refs, c.images)
			}
		})
	}
}

func TestChooseRefusesWhatItCannotBuild(t *testing.T) {
	cases := map[string]struct {
		req  Request
		want string
	}{
		"audio":                     {Request{Node: "asset.vo", Recipe: "audio.tts"}, "is not one this plugin builds"},
		"video without an image":    {Request{Node: "asset.clip", Recipe: "video.image_to_video"}, "needs an input image"},
		"unknown workflow":          {Request{Node: "a", Recipe: "image.x", Annotations: map[string]string{"comfy.org/workflow": "upscale"}}, "not a built-in workflow"},
		"video workflow for images": {Request{Node: "a", Recipe: "image.x", Annotations: map[string]string{"comfy.org/workflow": "text_to_video"}}, "does not make what recipe image.x makes"},
		"misspelled annotation":     {Request{Node: "a", Recipe: "image.x", Annotations: map[string]string{"comfy.org/checkpoint": "sdxl.safetensors"}}, "not one this plugin reads"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := Choose(c.req)
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeInvalidInput || !strings.Contains(e.Message, c.want) {
				t.Errorf("err = %v, want invalid_input containing %q", err, c.want)
			}
		})
	}
}

func TestModelsPrecedence(t *testing.T) {
	w := Workflows["edit"]
	if got := w.DefaultModels(); got != (Models{"qwen_image_edit_2511_fp8mixed.safetensors", "qwen_2.5_vl_7b_fp8_scaled.safetensors", "qwen_image_vae.safetensors"}) {
		t.Fatalf("defaults = %+v", got)
	}

	configured := map[string]Models{"edit": {DiffusionModel: "config.safetensors", VAE: "config_vae.safetensors"}}
	req := Request{}

	if got := ChooseModels(w, req, configured); got.DiffusionModel != "config.safetensors" || got.VAE != "config_vae.safetensors" || got.TextEncoder != "qwen_2.5_vl_7b_fp8_scaled.safetensors" {
		t.Errorf("config over defaults = %+v", got)
	}

	req.Model = "route.safetensors"
	if got := ChooseModels(w, req, configured); got.DiffusionModel != "route.safetensors" {
		t.Errorf("the route's model does not win over config: %+v", got)
	}

	req.Annotations = map[string]string{"comfy.org/diffusion_model": "asset.safetensors", "comfy.org/text_encoder": "te.safetensors"}
	if got := ChooseModels(w, req, configured); got != (Models{"asset.safetensors", "te.safetensors", "config_vae.safetensors"}) {
		t.Errorf("annotations do not win: %+v", got)
	}
}

func TestSeed(t *testing.T) {
	a, _ := Seed(Request{Node: "asset.key_art"})
	b, _ := Seed(Request{Node: "asset.key_art"})
	c, _ := Seed(Request{Node: "asset.vo[en]"})
	if a != b || a == c || a > maxSeed {
		t.Errorf("derived seeds: %d, %d, %d", a, b, c)
	}

	if s, err := Seed(Request{Params: map[string]any{"seed": 42}}); err != nil || s != 42 {
		t.Errorf("seed param = %d, %v", s, err)
	}
	for _, bad := range []any{-1, 1.5, "7"} {
		if _, err := Seed(Request{Params: map[string]any{"seed": bad}}); err == nil {
			t.Errorf("seed %v is accepted", bad)
		}
	}
}

func TestSize(t *testing.T) {
	cases := []struct {
		workflow string
		params   paramSet
		w, h     int
		explicit bool
	}{
		{"text_to_image", nil, 1024, 1024, false},
		{"text_to_image", paramSet{"aspect_ratio": "16:9"}, 1360, 768, true},
		{"text_to_image", paramSet{"aspect_ratio": "9:16"}, 768, 1360, true},
		{"text_to_image", paramSet{"width": 1080, "height": 1920}, 1088, 1920, true},
		{"text_to_image", paramSet{"width": 1200, "aspect_ratio": "4:5"}, 1200, 1504, true},
		{"image_to_video", nil, 1280, 704, false},
		{"image_to_video", paramSet{"aspect_ratio": "9:16"}, 704, 1280, true},
	}

	for _, c := range cases {
		w, h, explicit, err := Size(Workflows[c.workflow], c.params)
		if err != nil || w != c.w || h != c.h || explicit != c.explicit {
			t.Errorf("%s %v = %dx%d %v %v, want %dx%d %v", c.workflow, c.params, w, h, explicit, err, c.w, c.h, c.explicit)
		}
	}

	if _, _, _, err := Size(Workflows["text_to_image"], paramSet{"aspect_ratio": "wide"}); err == nil {
		t.Error("aspect_ratio wide is accepted")
	}
}

func TestFrames(t *testing.T) {
	cases := []struct {
		params paramSet
		fps    float64
		frames int
	}{
		{nil, 24, 121},
		{paramSet{"duration": "6s"}, 24, 145},
		{paramSet{"duration": 3}, 24, 73},
		{paramSet{"duration": "2s", "fps": 16}, 16, 33},
		{paramSet{"frames": 50}, 24, 49},
	}

	for _, c := range cases {
		fps, frames, err := Frames(c.params)
		if err != nil || fps != c.fps || frames != c.frames {
			t.Errorf("%v = %g fps, %d frames, %v; want %g, %d", c.params, fps, frames, err, c.fps, c.frames)
		}
	}

	if _, _, err := Frames(paramSet{"duration": "soon"}); err == nil {
		t.Error("duration soon is accepted")
	}
}

func TestComposePrompt(t *testing.T) {
	req := yetiRequest()
	req.Inputs = append(req.Inputs,
		Input{Node: "copy.tagline[en]", Kind: "copy", Text: "The festival is here"},
		Input{Node: "entity.yeti2", Kind: "entity", Prompt: "A white yeti with two curled horns."},
	)

	want := `the yeti at the festival gate. a dark blue and amber color scheme. a white yeti with two curled horns. the text "The festival is here"`
	if got := ComposePrompt(req); got != want {
		t.Errorf("prompt =\n%s\nwant\n%s", got, want)
	}

	if got := ComposePrompt(Request{}); got != "" {
		t.Errorf("empty request prompt = %q", got)
	}
}

// linksResolve checks that every link in a prompt names a node in it.
func linksResolve(t *testing.T, p Prompt) {
	t.Helper()

	for id, n := range p {
		for input, v := range n.Inputs {
			if link, ok := v.([]any); ok {
				if _, exists := p[link[0].(string)]; !exists {
					t.Errorf("%s.%s links to missing node %v", id, input, link[0])
				}
			}
		}
	}
}

func TestFillEdit(t *testing.T) {
	req := yetiRequest()
	req.Params = map[string]any{"negative_prompt": "blurry", "count": 2, "steps": 30, "cfg": 2.5}

	w, images, err := Choose(req)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Fill(w, req, nil, []string{"orc/orc-front.png", "orc/orc-back.png"})
	if err != nil {
		t.Fatal(err)
	}
	linksResolve(t, p)

	if len(images) != 2 || p["image1"].Inputs["image"] != "orc/orc-front.png" || p["image2"].Inputs["image"] != "orc/orc-back.png" {
		t.Errorf("images: %v, %+v, %+v", images, p["image1"], p["image2"])
	}
	if _, ok := p["image3"]; ok {
		t.Error("the unused third loader is still there")
	}
	if _, ok := p["encode_positive"].Inputs["image3"]; ok {
		t.Error("the encoder still links the unused third image")
	}
	if p["encode_positive"].Inputs["prompt"] != ComposePrompt(req) || p["encode_negative"].Inputs["prompt"] != "blurry" {
		t.Errorf("prompts: %v / %v", p["encode_positive"].Inputs["prompt"], p["encode_negative"].Inputs["prompt"])
	}
	s := p["sampler"].Inputs
	seed, _ := Seed(req)
	if s["seed"] != seed || s["steps"] != 30 || s["cfg"] != 2.5 || p["latent"].Inputs["amount"] != 2 {
		t.Errorf("sampler = %v, latent = %v", s, p["latent"].Inputs)
	}
	if p["scale"].ClassType != "FluxKontextImageScale" {
		t.Errorf("without a size the first image sets the size, but scale is %s", p["scale"].ClassType)
	}
	if p["save"].Inputs["filename_prefix"] != "orc/image/asset.key_art" {
		t.Errorf("prefix = %v", p["save"].Inputs["filename_prefix"])
	}

	// A size replaces the scaler.
	req.Params = map[string]any{"aspect_ratio": "1:1"}
	p, err = Fill(w, req, nil, []string{"orc/orc-front.png"})
	if err != nil {
		t.Fatal(err)
	}
	linksResolve(t, p)
	if sc := p["scale"]; sc.ClassType != "ImageScale" || sc.Inputs["width"] != 1024 || sc.Inputs["height"] != 1024 {
		t.Errorf("scale = %+v", sc)
	}
}

func TestFillVideo(t *testing.T) {
	req := Request{Node: "asset.hero_clip", Recipe: "video.image_to_video", Prompt: "the yeti waves", Model: "wan_custom.safetensors",
		Params:      map[string]any{"duration": "6s", "aspect_ratio": "9:16"},
		Annotations: map[string]string{"comfy.org/vae": "my_vae.safetensors"},
		Inputs:      []Input{{Node: "asset.key_art", Kind: "asset", Refs: []string{"sha256:art"}, Files: []File{png("sha256:art")}}},
	}

	w, _, err := Choose(req)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Fill(w, req, nil, []string{"orc/orc-art.png"})
	if err != nil {
		t.Fatal(err)
	}
	linksResolve(t, p)

	l := p["latent"].Inputs
	if l["length"] != 145 || l["width"] != 704 || l["height"] != 1280 || p["video"].Inputs["fps"] != 24.0 {
		t.Errorf("latent = %v, video = %v", l, p["video"].Inputs)
	}
	if p["unet"].Inputs["unet_name"] != "wan_custom.safetensors" || p["vae"].Inputs["vae_name"] != "my_vae.safetensors" || p["clip"].Inputs["clip_name"] != "umt5_xxl_fp8_e4m3fn_scaled.safetensors" {
		t.Errorf("models: %v %v %v", p["unet"].Inputs, p["clip"].Inputs, p["vae"].Inputs)
	}
	if p["negative"].Inputs["text"] != wanNegative {
		t.Error("the video workflow does not default to Wan's negative prompt")
	}
	if p["save"].ClassType != "SaveVideo" || p["save"].Inputs["format"] != "mp4" {
		t.Errorf("save = %+v", p["save"])
	}

	// Text to video drops the start image.
	req.Recipe, req.Inputs = "video.text_to_video", nil
	w, _, _ = Choose(req)
	p, err = Fill(w, req, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	linksResolve(t, p)
	if _, ok := p["latent"].Inputs["start_image"]; ok {
		t.Error("text to video keeps a start image")
	}
}

func TestFillRefusesBadParams(t *testing.T) {
	for _, params := range []map[string]any{
		{"steps": 0},
		{"cfg": "high"},
		{"count": 100},
		{"negative_prompt": 3},
		{"width": 12.5},
	} {
		req := Request{Node: "asset.bg", Recipe: "image.bg", Params: params}
		w, _, _ := Choose(req)
		if _, err := Fill(w, req, nil, nil); err == nil {
			t.Errorf("params %v are accepted", params)
		}
	}
}

// Every built-in workflow is valid JSON whose links resolve, and the prompt
// round-trips through JSON as ComfyUI receives it.
func TestBuiltInWorkflows(t *testing.T) {
	for name, w := range Workflows {
		p, err := w.Load()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		linksResolve(t, p)
		for _, id := range []string{"unet", "clip", "vae", "sampler", "save"} {
			if _, ok := p[id]; !ok {
				t.Errorf("%s has no %s node", name, id)
			}
		}
		if _, err := json.Marshal(p); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
