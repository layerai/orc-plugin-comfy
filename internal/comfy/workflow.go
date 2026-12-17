package comfy

import (
	"embed"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

//go:embed workflows/*.json
var workflowFiles embed.FS

// AnnotationDomain is the domain of the asset annotations the plugin reads.
const AnnotationDomain = "comfy.org"

// Annotations the plugin reads, without the domain.
const (
	AnnotationWorkflow       = "workflow"
	AnnotationDiffusionModel = "diffusion_model"
	AnnotationTextEncoder    = "text_encoder"
	AnnotationVAE            = "vae"
)

var annotationNames = []string{AnnotationWorkflow, AnnotationDiffusionModel, AnnotationTextEncoder, AnnotationVAE}

// wanNegative is the negative prompt of ComfyUI's Wan 2.2 template, which the
// model was tuned with.
const wanNegative = "色调艳丽，过曝，静态，细节模糊不清，字幕，风格，作品，画作，画面，静止，整体发灰，最差质量，低质量，JPEG压缩残留，丑陋的，残缺的，多余的手指，画得不好的手部，画得不好的脸部，畸形的，毁容的，形态畸形的肢体，手指融合，静止不动的画面，杂乱的背景，三条腿，背景人很多，倒着走"

// Workflow is a built-in workflow: a ComfyUI prompt in API format whose node
// IDs name their role, so the plugin knows what to fill in.
type Workflow struct {
	Name string

	// Video workflows make video; the rest make images.
	Video bool

	// MinImages and MaxImages bound the input images the workflow takes,
	// loaded by nodes image1, image2 and so on.
	MinImages, MaxImages int

	// Width and Height are the default size, and Step what sizes round to.
	Width, Height, Step int

	file string
}

// Workflows are the built-in workflows, by name.
var Workflows = map[string]Workflow{
	"text_to_image":  {Name: "text_to_image", file: "text_to_image.json", Width: 1024, Height: 1024, Step: 16},
	"image_to_image": {Name: "image_to_image", file: "image_to_image.json", MinImages: 1, MaxImages: 1, Width: 1024, Height: 1024, Step: 16},
	"edit":           {Name: "edit", file: "edit.json", MinImages: 1, MaxImages: 3, Width: 1024, Height: 1024, Step: 16},
	"image_to_video": {Name: "image_to_video", file: "image_to_video.json", Video: true, MinImages: 1, MaxImages: 1, Width: 1280, Height: 704, Step: 32},
	"text_to_video":  {Name: "text_to_video", file: "image_to_video.json", Video: true, Width: 1280, Height: 704, Step: 32},
}

// Recipes are the recipe patterns the plugin builds.
var Recipes = []string{"image.*", "video.image_to_video", "video.text_to_video"}

// Prompt is a ComfyUI prompt in API format: node ID to node.
type Prompt map[string]*Node

// Node is one node of a prompt. An input is a literal or a link, a
// [node ID, output index] pair.
type Node struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
}

// Load returns a fresh copy of the workflow's prompt.
func (w Workflow) Load() (Prompt, error) {
	data, err := workflowFiles.ReadFile("workflows/" + w.file)
	if err != nil {
		return nil, err
	}

	var p Prompt
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("workflow %s: %w", w.Name, err)
	}

	if w.Name == "text_to_video" {
		delete(p, "image1")
		delete(p["latent"].Inputs, "start_image")
	}

	return p, nil
}

// Models are the model files a workflow loads.
type Models struct {
	DiffusionModel string `json:"diffusion_model,omitempty"`
	TextEncoder    string `json:"text_encoder,omitempty"`
	VAE            string `json:"vae,omitempty"`
}

// DefaultModels returns the model files a workflow loads unless told
// otherwise.
func (w Workflow) DefaultModels() Models {
	p, err := w.Load()
	if err != nil {
		return Models{}
	}

	return Models{
		DiffusionModel: str(p["unet"].Inputs["unet_name"]),
		TextEncoder:    str(p["clip"].Inputs["clip_name"]),
		VAE:            str(p["vae"].Inputs["vae_name"]),
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// ---- Choosing ----

// Image is an input image to upload: a stored file.
type Image struct {
	Ref       string
	MediaType string
}

// Choose picks the workflow for a request and the input images it takes, in
// the order it loads them.
func Choose(req Request) (Workflow, []Image, error) {
	if err := checkAnnotations(req.Annotations); err != nil {
		return Workflow{}, nil, err
	}

	images := InputImages(req.Inputs)
	named := annotation(req, AnnotationWorkflow)

	var w Workflow
	switch {
	case strings.HasPrefix(req.Recipe, "image."):
		w = Workflows["text_to_image"]
		if len(images) > 0 {
			w = Workflows["edit"]
		}
	case req.Recipe == "video.image_to_video":
		w = Workflows["image_to_video"]
	case req.Recipe == "video.text_to_video":
		w = Workflows["text_to_video"]
	default:
		return Workflow{}, nil, errorf(CodeInvalidInput, "recipe %s is not one this plugin builds; it builds %s", req.Recipe, strings.Join(Recipes, ", "))
	}

	if named != "" {
		chosen, ok := Workflows[named]
		if !ok {
			return Workflow{}, nil, errorf(CodeInvalidInput, "%s/%s names %q, which is not a built-in workflow (%s)", AnnotationDomain, AnnotationWorkflow, named, strings.Join(workflowNames(), ", "))
		}
		if chosen.Video != w.Video {
			return Workflow{}, nil, errorf(CodeInvalidInput, "%s/%s names %s, which does not make what recipe %s makes", AnnotationDomain, AnnotationWorkflow, named, req.Recipe)
		}
		w = chosen
	}

	if len(images) < w.MinImages {
		return Workflow{}, nil, errorf(CodeInvalidInput, "workflow %s needs an input image (a png, jpeg or webp from an asset, material or entity), and %s has none", w.Name, req.Node)
	}
	if len(images) > w.MaxImages {
		images = images[:w.MaxImages]
	}

	return w, images, nil
}

func workflowNames() []string {
	names := make([]string, 0, len(Workflows))
	for name := range Workflows {
		names = append(names, name)
	}
	sort.Strings(names)

	return names
}

func annotation(req Request, name string) string {
	return req.Annotations[AnnotationDomain+"/"+name]
}

// checkAnnotations refuses a comfy.org annotation the plugin does not read,
// which is likely a typo.
func checkAnnotations(annotations map[string]string) error {
	for key := range annotations {
		name, ok := strings.CutPrefix(key, AnnotationDomain+"/")
		if ok && !slices.Contains(annotationNames, name) {
			return errorf(CodeInvalidInput, "annotation %s is not one this plugin reads (%s/ followed by %s)", key, AnnotationDomain, strings.Join(annotationNames, ", "))
		}
	}

	return nil
}

var imageTypes = []string{"image/png", "image/jpeg", "image/webp"}

// InputImages lists the images a request's inputs carry that ComfyUI can
// load: upstream assets' outputs first, then materials, then entities' views
// (front first) and reference files.
func InputImages(inputs []Input) []Image {
	rank := map[string]int{"asset": 0, "material": 1, "entity": 2}

	ordered := slices.Clone(inputs)
	sort.SliceStable(ordered, func(i, j int) bool {
		ri, iok := rank[ordered[i].Kind]
		rj, jok := rank[ordered[j].Kind]
		if !iok {
			ri = 9
		}
		if !jok {
			rj = 9
		}
		return ri < rj
	})

	var images []Image
	seen := map[string]bool{}
	add := func(in Input, ref string) {
		f, ok := in.file(ref)
		mediaType, _, _ := strings.Cut(f.MediaType, ";")
		if !ok || seen[ref] || !slices.Contains(imageTypes, strings.TrimSpace(mediaType)) {
			return
		}
		seen[ref] = true
		images = append(images, Image{Ref: ref, MediaType: strings.TrimSpace(mediaType)})
	}

	for _, in := range ordered {
		views := make([]string, 0, len(in.Views))
		for view := range in.Views {
			views = append(views, view)
		}
		sort.Slice(views, func(i, j int) bool {
			if (views[i] == "front") != (views[j] == "front") {
				return views[i] == "front"
			}
			return views[i] < views[j]
		})
		for _, view := range views {
			add(in, in.Views[view])
		}
		for _, ref := range in.Refs {
			add(in, ref)
		}
	}

	return images
}

// ---- Filling in ----

// Fill builds the prompt to queue: the workflow with the request's prompt,
// models, parameters and the uploaded images' names filled in.
func Fill(w Workflow, req Request, configured map[string]Models, uploaded []string) (Prompt, error) {
	p, err := w.Load()
	if err != nil {
		return nil, err
	}
	params := params(req.Params)

	// Models.
	m := ChooseModels(w, req, configured)
	p["unet"].Inputs["unet_name"] = m.DiffusionModel
	p["clip"].Inputs["clip_name"] = m.TextEncoder
	p["vae"].Inputs["vae_name"] = m.VAE

	// Text.
	positive, negative := "positive", "negative"
	key := "text"
	if w.Name == "edit" {
		positive, negative, key = "encode_positive", "encode_negative", "prompt"
	}
	p[positive].Inputs[key] = ComposePrompt(req)
	neg, err := params.string("negative_prompt")
	if err != nil {
		return nil, err
	}
	if neg == "" && w.Video {
		neg = wanNegative
	}
	p[negative].Inputs[key] = neg

	// Sampling.
	sampler := p["sampler"].Inputs
	seed, err := Seed(req)
	if err != nil {
		return nil, err
	}
	sampler["seed"] = seed
	if err := params.setInt(sampler, "steps", "steps", 1, 10000); err != nil {
		return nil, err
	}
	if err := params.setFloat(sampler, "cfg", "cfg", 0, 100); err != nil {
		return nil, err
	}
	for _, name := range []string{"sampler", "scheduler"} {
		v, err := params.string(name)
		if err != nil {
			return nil, err
		}
		if v != "" {
			sampler[map[string]string{"sampler": "sampler_name", "scheduler": "scheduler"}[name]] = v
		}
	}
	if w.Name == "image_to_image" {
		if err := params.setFloat(sampler, "strength", "denoise", 0, 1); err != nil {
			return nil, err
		}
	}

	// Size.
	width, height, explicit, err := Size(w, params)
	if err != nil {
		return nil, err
	}
	switch w.Name {
	case "text_to_image", "image_to_video", "text_to_video":
		p["latent"].Inputs["width"], p["latent"].Inputs["height"] = width, height
	case "image_to_image":
		p["scale"].Inputs["width"], p["scale"].Inputs["height"] = width, height
	case "edit":
		// Without a size, the output follows the first image's aspect.
		if explicit {
			p["scale"] = &Node{ClassType: "ImageScale", Inputs: map[string]any{"image": []any{"image1", 0}, "upscale_method": "lanczos", "width": width, "height": height, "crop": "center"}}
		}
	}

	// How many.
	count, err := params.int("count", 1, 16)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		count = 1
	}
	switch w.Name {
	case "image_to_image", "edit":
		p["latent"].Inputs["amount"] = count
	default:
		p["latent"].Inputs["batch_size"] = count
	}

	// Video length.
	if w.Video {
		fps, frames, err := Frames(params)
		if err != nil {
			return nil, err
		}
		p["latent"].Inputs["length"] = frames
		p["video"].Inputs["fps"] = fps
	}

	// Images: load the uploaded ones, and drop the loaders of the rest.
	for i := 1; i <= w.MaxImages; i++ {
		id := "image" + strconv.Itoa(i)
		if i <= len(uploaded) {
			p[id].Inputs["image"] = uploaded[i-1]
			continue
		}
		delete(p, id)
		for _, n := range p {
			for k, v := range n.Inputs {
				if link, ok := v.([]any); ok && len(link) == 2 && link[0] == id {
					delete(n.Inputs, k)
				}
			}
		}
	}

	prefix := "orc/image"
	if w.Video {
		prefix = "orc/video"
	}
	p["save"].Inputs["filename_prefix"] = prefix + "/" + safeName(req.Node)

	return p, nil
}

// ChooseModels picks the model files, highest first: the asset's comfy.org
// annotations, the route's model (the diffusion model), the plugin's config,
// then the workflow's defaults.
func ChooseModels(w Workflow, req Request, configured map[string]Models) Models {
	m := w.DefaultModels()

	if c, ok := configured[w.Name]; ok {
		m = overlay(m, c)
	}
	if req.Model != "" {
		m.DiffusionModel = req.Model
	}

	return overlay(m, Models{
		DiffusionModel: annotation(req, AnnotationDiffusionModel),
		TextEncoder:    annotation(req, AnnotationTextEncoder),
		VAE:            annotation(req, AnnotationVAE),
	})
}

func overlay(m, over Models) Models {
	if over.DiffusionModel != "" {
		m.DiffusionModel = over.DiffusionModel
	}
	if over.TextEncoder != "" {
		m.TextEncoder = over.TextEncoder
	}
	if over.VAE != "" {
		m.VAE = over.VAE
	}

	return m
}

// Seed is the asset's seed param, or one derived from its node ID, so a
// rebuild of the same asset samples the same noise.
func Seed(req Request) (uint64, error) {
	if v, ok := req.Params["seed"]; ok {
		f, ok := number(v)
		if !ok || f < 0 || f != math.Trunc(f) || f > float64(maxSeed) {
			return 0, errorf(CodeInvalidInput, "seed must be a whole number from 0 to %d, got %v", maxSeed, v)
		}
		return uint64(f), nil
	}

	h := fnv.New64a()
	h.Write([]byte(req.Node))

	return h.Sum64() & maxSeed, nil
}

// maxSeed keeps derived seeds exact in JSON, whose numbers are doubles.
const maxSeed = 1<<53 - 1

var ratioPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*[:/x]\s*(\d+(?:\.\d+)?)$`)

// Size is the output size: width and height params, or an aspect_ratio at
// the workflow's default area, rounded to the workflow's step. explicit
// reports whether the asset asked for a size at all.
func Size(w Workflow, params paramSet) (width, height int, explicit bool, err error) {
	pw, err := params.int("width", 1, 16384)
	if err != nil {
		return 0, 0, false, err
	}
	ph, err := params.int("height", 1, 16384)
	if err != nil {
		return 0, 0, false, err
	}
	ratio, err := params.string("aspect_ratio")
	if err != nil {
		return 0, 0, false, err
	}

	r := float64(w.Width) / float64(w.Height)
	if ratio != "" {
		m := ratioPattern.FindStringSubmatch(ratio)
		if m == nil {
			return 0, 0, false, errorf(CodeInvalidInput, "aspect_ratio must look like 16:9, got %q", ratio)
		}
		a, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseFloat(m[2], 64)
		if a <= 0 || b <= 0 {
			return 0, 0, false, errorf(CodeInvalidInput, "aspect_ratio must look like 16:9, got %q", ratio)
		}
		r = a / b
	}

	round := func(v float64) int {
		n := int(math.Round(v/float64(w.Step))) * w.Step
		return max(n, w.Step)
	}

	switch {
	case pw > 0 && ph > 0:
		return round(float64(pw)), round(float64(ph)), true, nil
	case pw > 0:
		return round(float64(pw)), round(float64(pw) / r), true, nil
	case ph > 0:
		return round(float64(ph) * r), round(float64(ph)), true, nil
	case ratio != "":
		area := float64(w.Width * w.Height)
		width := math.Sqrt(area * r)
		return round(width), round(width / r), true, nil
	}

	return w.Width, w.Height, false, nil
}

// Frames is a video's frame rate and length: frames, or duration at fps,
// rounded to the 4n+1 frames Wan generates.
func Frames(params paramSet) (float64, int, error) {
	fps := 24.0
	if _, ok := params["fps"]; ok {
		v, ok := number(params["fps"])
		if !ok || v < 1 || v > 120 {
			return 0, 0, errorf(CodeInvalidInput, "fps must be a number from 1 to 120, got %v", params["fps"])
		}
		fps = v
	}

	frames := 121
	if v, ok := params["frames"]; ok {
		n, ok := number(v)
		if !ok || n < 1 {
			return 0, 0, errorf(CodeInvalidInput, "frames must be a positive number, got %v", v)
		}
		frames = int(n)
	} else if v, ok := params["duration"]; ok {
		seconds, err := duration(v)
		if err != nil {
			return 0, 0, err
		}
		frames = int(math.Round(seconds*fps)) + 1
	}

	frames = int(math.Round(float64(frames-1)/4))*4 + 1

	return fps, max(frames, 1), nil
}

func duration(v any) (float64, error) {
	if f, ok := number(v); ok && f > 0 {
		return f, nil
	}

	s, _ := v.(string)
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "s")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return 0, errorf(CodeInvalidInput, "duration must be seconds, like 5s, got %v", v)
	}

	return f, nil
}

func safeName(node string) string {
	var b strings.Builder
	for _, r := range node {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}

	return strings.Trim(b.String(), "_")
}

// ---- Params ----

type paramSet map[string]any

func params(p map[string]any) paramSet {
	if p == nil {
		return paramSet{}
	}

	return p
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}

	return 0, false
}

func (p paramSet) string(name string) (string, error) {
	v, ok := p[name]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", errorf(CodeInvalidInput, "%s must be text, got %v", name, v)
	}

	return s, nil
}

// int returns a whole-number param within [lo, hi], or 0 when it is absent.
func (p paramSet) int(name string, lo, hi int) (int, error) {
	v, ok := p[name]
	if !ok || v == nil {
		return 0, nil
	}
	f, ok := number(v)
	if !ok || f != math.Trunc(f) || f < float64(lo) || f > float64(hi) {
		return 0, errorf(CodeInvalidInput, "%s must be a whole number from %d to %d, got %v", name, lo, hi, v)
	}

	return int(f), nil
}

func (p paramSet) setInt(inputs map[string]any, name, input string, lo, hi int) error {
	if _, ok := p[name]; !ok {
		return nil
	}
	n, err := p.int(name, lo, hi)
	if err != nil {
		return err
	}
	inputs[input] = n

	return nil
}

func (p paramSet) setFloat(inputs map[string]any, name, input string, lo, hi float64) error {
	v, ok := p[name]
	if !ok {
		return nil
	}
	f, ok := number(v)
	if !ok || f < lo || f > hi {
		return errorf(CodeInvalidInput, "%s must be a number from %g to %g, got %v", name, lo, hi, v)
	}
	inputs[input] = f

	return nil
}
