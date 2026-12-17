// Package e2e runs the plugin inside orc against a fake ComfyUI server:
// orc init, then orc build, then orc plan.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// coreNodes are the ComfyUI node classes the built-in workflows may use.
var coreNodes = map[string]bool{
	"UNETLoader": true, "CLIPLoader": true, "VAELoader": true, "LoadImage": true,
	"CLIPTextEncode": true, "TextEncodeQwenImageEditPlus": true, "FluxKontextMultiReferenceLatentMethod": true,
	"ModelSamplingAuraFlow": true, "ModelSamplingSD3": true, "CFGNorm": true,
	"EmptySD3LatentImage": true, "Wan22ImageToVideoLatent": true, "RepeatLatentBatch": true,
	"ImageScale": true, "FluxKontextImageScale": true, "VAEEncode": true, "VAEDecode": true,
	"KSampler": true, "SaveImage": true, "CreateVideo": true, "SaveVideo": true,
}

type node struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
}

// fakeComfy is a ComfyUI server: uploads go to its input folder, prompts
// finish on the second history read, and /view serves what they saved.
type fakeComfy struct {
	mu sync.Mutex

	server *httptest.Server

	uploads []upload
	prompts map[string]map[string]node
	order   []string
	reads   map[string]int
	views   int
}

type upload struct {
	filename, subfolder, contentType string
	size                             int
	contentLength                    int64
}

func newFake(t *testing.T) *fakeComfy {
	t.Helper()

	f := &fakeComfy{prompts: map[string]map[string]node{}, reads: map[string]int{}}
	mux := http.NewServeMux()

	mux.HandleFunc("POST /upload/image", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		file, header, err := r.FormFile("image")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		content, _ := io.ReadAll(file)

		f.mu.Lock()
		f.uploads = append(f.uploads, upload{header.Filename, r.FormValue("subfolder"), header.Header.Get("Content-Type"), len(content), r.ContentLength})
		f.mu.Unlock()

		writeJSON(w, http.StatusOK, map[string]string{"name": header.Filename, "subfolder": r.FormValue("subfolder"), "type": r.FormValue("type")})
	})

	mux.HandleFunc("POST /prompt", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Prompt   map[string]node `json:"prompt"`
			ClientID string          `json:"client_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if problem := check(body.Prompt); problem != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"type": "invalid_prompt", "message": problem}, "node_errors": map[string]any{}})
			return
		}

		f.mu.Lock()
		id := fmt.Sprintf("p-%d", len(f.order)+1)
		f.prompts[id] = body.Prompt
		f.order = append(f.order, id)
		f.mu.Unlock()

		writeJSON(w, http.StatusOK, map[string]any{"prompt_id": id, "number": len(f.order), "node_errors": map[string]any{}})
	})

	mux.HandleFunc("GET /history/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")

		f.mu.Lock()
		defer f.mu.Unlock()
		p, ok := f.prompts[id]
		f.reads[id]++
		if !ok || f.reads[id] < 2 {
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}

		save := p["save"]
		prefix, _ := save.Inputs["filename_prefix"].(string)
		dir, base := path.Split(prefix)
		ext := ".png"
		if save.ClassType == "SaveVideo" {
			ext = ".mp4"
		}
		images := []map[string]string{{"filename": base + "_00001_" + ext, "subfolder": strings.TrimSuffix(dir, "/"), "type": "output"}}

		writeJSON(w, http.StatusOK, map[string]any{id: map[string]any{
			"prompt":  []any{},
			"outputs": map[string]any{"save": map[string]any{"images": images}},
			"status":  map[string]any{"status_str": "success", "completed": true, "messages": []any{}},
		}})
	})

	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		var running []any
		for _, id := range f.order {
			if f.reads[id] < 2 {
				running = append(running, []any{0, id, map[string]any{}, map[string]any{}, []any{}})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"queue_running": running, "queue_pending": []any{}})
	})

	mux.HandleFunc("GET /view", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.views++
		f.mu.Unlock()

		if r.URL.Query().Get("type") != "output" {
			http.Error(w, "not an output", http.StatusBadRequest)
			return
		}
		if strings.HasSuffix(r.URL.Query().Get("filename"), ".mp4") {
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprintf(w, "mp4 of %s", r.URL.Query().Get("filename"))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes(t, r.URL.Query().Get("filename")))
	})

	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)

	return f
}

// check refuses a prompt with a node that is not a core node, or a link to
// a node that is not in it, as ComfyUI's validation would.
func check(p map[string]node) string {
	for id, n := range p {
		if !coreNodes[n.ClassType] {
			return fmt.Sprintf("node %s: %s is not a core node", id, n.ClassType)
		}
		for input, v := range n.Inputs {
			if link, ok := v.([]any); ok {
				if _, exists := p[fmt.Sprint(link[0])]; !exists {
					return fmt.Sprintf("node %s input %s links to missing node %v", id, input, link[0])
				}
			}
		}
	}

	return ""
}

func pngBytes(t *testing.T, seed string) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = seed[i%len(seed)]
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// promptFor returns the prompt queued for an asset, by its save prefix.
func (f *fakeComfy) promptFor(t *testing.T, asset string) map[string]node {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	var found map[string]node
	for _, id := range f.order {
		prefix, _ := f.prompts[id]["save"].Inputs["filename_prefix"].(string)
		if strings.HasSuffix(prefix, "/"+asset) {
			found = f.prompts[id]
		}
	}
	if found == nil {
		t.Fatalf("no prompt for %s", asset)
	}

	return found
}

// ---- Project ----

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..")
}

func buildPlugin(t *testing.T, dir string) {
	t.Helper()

	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", filepath.Join(dir, "comfy.wasm"), ".")
	cmd.Dir = repoRoot()
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the plugin: %v\n%s", err, out)
	}
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()

	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func orc(t *testing.T, args ...string) string {
	t.Helper()

	cmd := exec.Command("go", append([]string{"tool", "orc"}, args...)...)
	cmd.Dir = repoRoot()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("orc %s: %v\n%s", strings.Join(args, " "), err, out.String())
	}

	return out.String()
}

const assets = `version: orc/v1
kind: Asset
name: key_art
recipe: image.key_art
prompt: the yeti at the festival gate
uses: [entity.yeti]
aspect_ratio: "4:5"
---
version: orc/v1
kind: Asset
name: background
recipe: image.background
prompt: a snowy festival square at night
annotations:
  comfy.org/diffusion_model: %s
  other.example/model: anything
---
version: orc/v1
kind: Asset
name: hero_clip
recipe: video.image_to_video
prompt: the yeti waves at the camera
from: asset.key_art
duration: 6s
`

func project(t *testing.T, f *fakeComfy) string {
	t.Helper()

	t.Setenv("ORC_CACHE_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := t.TempDir()
	buildPlugin(t, root)

	write(t, root, "project.yaml", fmt.Sprintf(`version: orc/v1
kind: Project
name: comfy-e2e
plugins:
  comfy: { path: comfy.wasm, config: { server: %q } }
routes:
  generate:
    "image.*": comfy
    "video.*": comfy
locales: [en]
`, f.server.URL))
	if err := os.WriteFile(filepath.Join(root, "yeti_front.png"), pngBytes(t, "front view of the yeti"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, root, "entities.yaml", `version: orc/v1
kind: Entity
name: yeti
type: character
refs: { front: yeti_front.png }
prompt: a white yeti with two curled horns
`)
	write(t, root, "assets.yaml", fmt.Sprintf(assets, "my_finetune.safetensors"))

	return root
}

func TestBuildWithComfy(t *testing.T) {
	f := newFake(t)
	root := project(t, f)

	out := orc(t, "init", "--yes", root)
	if !strings.Contains(out, "127.0.0.1") {
		t.Errorf("init does not ask for the server's host:\n%s", out)
	}

	out = orc(t, "build", "--yes", root)
	if !strings.Contains(out, "Build complete: 3 built") {
		t.Fatalf("build:\n%s", out)
	}

	// Key art edits the yeti's front view, uploaded as a form.
	if len(f.uploads) != 2 {
		t.Fatalf("uploads = %+v, want the yeti's front view and the key art", f.uploads)
	}
	front := f.uploads[0]
	if front.subfolder != "orc" || front.contentType != "image/png" || !strings.HasPrefix(front.filename, "orc-") || front.contentLength <= 0 {
		t.Errorf("front view upload = %+v", front)
	}

	keyArt := f.promptFor(t, "asset.key_art")
	if keyArt["encode_positive"].Inputs["prompt"] != "the yeti at the festival gate. a white yeti with two curled horns" {
		t.Errorf("key art prompt = %v", keyArt["encode_positive"].Inputs["prompt"])
	}
	if keyArt["image1"].Inputs["image"] != "orc/"+front.filename {
		t.Errorf("key art loads %v, uploaded %s", keyArt["image1"].Inputs["image"], front.filename)
	}
	if scale := keyArt["scale"]; scale.ClassType != "ImageScale" || scale.Inputs["width"] != float64(912) || scale.Inputs["height"] != float64(1152) {
		t.Errorf("key art scale = %+v", scale)
	}

	// The background has no references: text to image, with the model its
	// annotation names. The other domain's annotation never reaches it.
	background := f.promptFor(t, "asset.background")
	if background["latent"].ClassType != "EmptySD3LatentImage" || background["unet"].Inputs["unet_name"] != "my_finetune.safetensors" {
		t.Errorf("background = %+v / %+v", background["latent"], background["unet"])
	}

	// The clip starts from the key art the build made.
	clip := f.promptFor(t, "asset.hero_clip")
	if clip["latent"].Inputs["length"] != float64(145) || clip["image1"].Inputs["image"] != "orc/"+f.uploads[1].filename {
		t.Errorf("clip = %+v / %+v", clip["latent"].Inputs, clip["image1"].Inputs)
	}

	// Each output is in the store, from /view.
	var st struct {
		Nodes map[string]struct {
			Outputs []string `json:"outputs"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(readFile(t, root, ".orc/state.json")), &st); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"asset.key_art", "asset.background", "asset.hero_clip"} {
		if len(st.Nodes[id].Outputs) != 1 {
			t.Errorf("%s outputs = %v", id, st.Nodes[id].Outputs)
		}
	}
	if f.views != 3 {
		t.Errorf("views = %d, want 3", f.views)
	}

	if out := orc(t, "plan", root); !strings.Contains(out, "No changes. 3 outputs up to date.") {
		t.Errorf("plan after build:\n%s", out)
	}

	// Another plugin's annotation changes nothing; the plugin's own rebuilds
	// the background alone.
	write(t, root, "assets.yaml", strings.Replace(fmt.Sprintf(assets, "my_finetune.safetensors"), "other.example/model: anything", "other.example/model: else", 1))
	if out := orc(t, "plan", root); !strings.Contains(out, "No changes.") {
		t.Errorf("another domain's annotation changes the plan:\n%s", out)
	}

	write(t, root, "assets.yaml", fmt.Sprintf(assets, "other_finetune.safetensors"))
	out = orc(t, "plan", root)
	if !strings.Contains(out, "asset.background") || strings.Contains(out, "asset.key_art") || !strings.Contains(out, "Plan: 0 to create, 1 to rebuild") {
		t.Errorf("a comfy.org annotation change does not rebuild just the background:\n%s", out)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}
