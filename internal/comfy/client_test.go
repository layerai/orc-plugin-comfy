package comfy

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
)

// fakeHost answers requests by method and path, and records them.
type fakeHost struct {
	routes   map[string][]*HTTPResponse
	requests []HTTPRequest
	fetched  []string
	err      error
}

func (f *fakeHost) HTTP(req HTTPRequest) (*HTTPResponse, error) {
	f.requests = append(f.requests, req)
	if f.err != nil {
		return nil, f.err
	}

	u, _ := url.Parse(req.URL)
	key := req.Method + " " + u.Path
	answers := f.routes[key]
	if len(answers) == 0 {
		return &HTTPResponse{Status: 404, Body: []byte("not found")}, nil
	}
	resp := answers[0]
	if len(answers) > 1 {
		f.routes[key] = answers[1:]
	}

	return resp, nil
}

func (f *fakeHost) StoreFetch(rawURL, _ string) (string, string, error) {
	f.fetched = append(f.fetched, rawURL)
	return "sha256:out" + string(rune('0'+len(f.fetched))), "application/octet-stream", nil
}

func ok(body string) *HTTPResponse { return &HTTPResponse{Status: 200, Body: []byte(body)} }

func newClient(t *testing.T, routes map[string][]*HTTPResponse) (*Client, *fakeHost) {
	t.Helper()

	cfg, err := ParseConfig(func(key string) (string, bool) {
		if key == "server" {
			return "http://gpu-box.local:8188/comfy/", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{routes: routes}

	return &Client{Host: host, Config: cfg}, host
}

func TestParseConfig(t *testing.T) {
	get := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			v, ok := values[key]
			return v, ok
		}
	}

	cfg, err := ParseConfig(get(nil))
	if err != nil || cfg.Server.String() != DefaultServer || cfg.Credential != "" {
		t.Errorf("defaults = %+v, %v", cfg, err)
	}

	cfg, err = ParseConfig(get(map[string]string{"server": "https://comfy.example.com/", "credential": "true", "models": `{"edit": {"diffusion_model": "q.safetensors"}}`}))
	if err != nil || cfg.Server.Hostname() != "comfy.example.com" || cfg.Credential != CredentialName || cfg.Models["edit"].DiffusionModel != "q.safetensors" {
		t.Errorf("config = %+v, %v", cfg, err)
	}

	for _, bad := range []map[string]string{
		{"server": "ftp://box"},
		{"server": "http://"},
		{"server": "http://user:pw@box"},
		{"server": "http://box?x=1"},
		{"credential": "yes"},
		{"models": `{"upscale": {}}`},
	} {
		if _, err := ParseConfig(get(bad)); err == nil {
			t.Errorf("config %v is accepted", bad)
		}
	}
}

func TestUploadSendsTheStoredFileAsAForm(t *testing.T) {
	c, host := newClient(t, map[string][]*HTTPResponse{
		"POST /comfy/upload/image": {ok(`{"name": "orc-0123456789abcdef.png", "subfolder": "orc", "type": "input"}`)},
	})

	name, err := c.Upload(Image{Ref: "sha256:0123456789abcdef0123", MediaType: "image/png"})
	if err != nil || name != "orc/orc-0123456789abcdef.png" {
		t.Fatalf("name = %q, %v", name, err)
	}

	form := host.requests[0].Multipart
	if form == nil || form.Fields["type"] != "input" || form.Fields["overwrite"] != "true" || len(form.Files) != 1 {
		t.Fatalf("form = %+v", form)
	}
	if f := form.Files[0]; f.Field != "image" || f.Ref != "sha256:0123456789abcdef0123" || f.Filename != "orc-0123456789abcdef.png" || f.MediaType != "image/png" {
		t.Errorf("file = %+v", f)
	}
	if host.requests[0].URL != "http://gpu-box.local:8188/comfy/upload/image" {
		t.Errorf("URL = %s", host.requests[0].URL)
	}
}

func TestQueue(t *testing.T) {
	c, host := newClient(t, map[string][]*HTTPResponse{
		"POST /comfy/prompt": {ok(`{"prompt_id": "p-1", "number": 3, "node_errors": {}}`)},
	})

	p, _ := Workflows["text_to_image"].Load()
	id, err := c.Queue(p)
	if err != nil || id != "p-1" {
		t.Fatalf("id = %q, %v", id, err)
	}

	var body struct {
		Prompt   Prompt `json:"prompt"`
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(host.requests[0].Body, &body); err != nil || body.ClientID != ClientID || body.Prompt["sampler"].ClassType != "KSampler" {
		t.Errorf("body = %s, %v", host.requests[0].Body, err)
	}
}

func TestQueueExplainsAMissingModel(t *testing.T) {
	refused := `{"error": {"type": "prompt_outputs_failed_validation", "message": "Prompt outputs failed validation", "details": ""},
	  "node_errors": {"unet": {"class_type": "UNETLoader", "errors": [{"type": "value_not_in_list", "message": "Value not in list", "details": "unet_name: 'z_image_turbo_bf16.safetensors' not in []"}]}}}`
	c, _ := newClient(t, map[string][]*HTTPResponse{"POST /comfy/prompt": {{Status: 400, Body: []byte(refused)}}})

	p, _ := Workflows["text_to_image"].Load()
	_, err := c.Queue(p)

	var e *Error
	if !errors.As(err, &e) || e.Code != CodeInvalidInput {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"unet (UNETLoader)", "z_image_turbo_bf16.safetensors' not in []", "model file the workflow loads is missing"} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("message does not say %q:\n%s", want, e.Message)
		}
	}
}

func TestPoll(t *testing.T) {
	done := `{"p-1": {"outputs": {"save": {"images": [
	    {"filename": "asset.key_art_00001_.png", "subfolder": "orc/image", "type": "output"},
	    {"filename": "preview.png", "subfolder": "", "type": "temp"}]}},
	  "status": {"status_str": "success", "completed": true, "messages": []}}}`

	c, host := newClient(t, map[string][]*HTTPResponse{
		"GET /comfy/history/p-1": {ok(`{}`), ok(done)},
		"GET /comfy/queue":       {ok(`{"queue_running": [[0, "p-1", {}, {}, []]], "queue_pending": []}`)},
	})

	// Running: not in the history yet, but in the queue.
	status, err := c.Poll("p-1")
	if err != nil || status.Done {
		t.Fatalf("first poll = %+v, %v", status, err)
	}

	status, err = c.Poll("p-1")
	if err != nil || !status.Done || len(status.Outputs) != 1 {
		t.Fatalf("second poll = %+v, %v", status, err)
	}
	if status.Outputs[0].MediaType != "image/png" || status.Outputs[0].Ref == "" {
		t.Errorf("output = %+v", status.Outputs[0])
	}
	if len(host.fetched) != 1 || host.fetched[0] != "http://gpu-box.local:8188/comfy/view?filename=asset.key_art_00001_.png&subfolder=orc%2Fimage&type=output" {
		t.Errorf("fetched = %v", host.fetched)
	}
}

func TestPollReportsAFailedOrForgottenPrompt(t *testing.T) {
	failed := `{"p-1": {"outputs": {}, "status": {"status_str": "error", "completed": false, "messages": [
	  ["execution_start", {"prompt_id": "p-1"}],
	  ["execution_error", {"prompt_id": "p-1", "node_id": "sampler", "node_type": "KSampler", "exception_message": "CUDA out of memory"}]]}}}`

	c, _ := newClient(t, map[string][]*HTTPResponse{"GET /comfy/history/p-1": {ok(failed)}})
	_, err := c.Poll("p-1")
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeRejected || !strings.Contains(e.Message, "sampler (KSampler): CUDA out of memory") {
		t.Errorf("failed prompt: %v", err)
	}

	c, _ = newClient(t, map[string][]*HTTPResponse{
		"GET /comfy/history/p-2": {ok(`{}`)},
		"GET /comfy/queue":       {ok(`{"queue_running": [], "queue_pending": [[1, "other", {}, {}, []]]}`)},
	})
	_, err = c.Poll("p-2")
	if !errors.As(err, &e) || e.Code != CodeNotFound {
		t.Errorf("forgotten prompt: %v", err)
	}
}

func TestUnreachableServerSaysWhere(t *testing.T) {
	c, host := newClient(t, nil)
	host.err = &Error{Code: CodeUnavailable, Message: "connection refused", Retryable: true}

	_, err := c.Poll("p-1")
	var e *Error
	if !errors.As(err, &e) || !e.Retryable || !strings.Contains(e.Message, "is ComfyUI running at http://gpu-box.local:8188/comfy?") {
		t.Errorf("err = %v", err)
	}
}

func TestCancel(t *testing.T) {
	c, host := newClient(t, map[string][]*HTTPResponse{"POST /comfy/api/jobs/p-1/cancel": {ok(`{}`)}})
	if err := c.Cancel("p-1"); err != nil || len(host.requests) != 1 {
		t.Errorf("jobs API cancel: %v, %d requests", err, len(host.requests))
	}

	// An older server without the jobs API.
	c, host = newClient(t, map[string][]*HTTPResponse{"POST /comfy/queue": {ok("")}, "POST /comfy/interrupt": {ok("")}})
	if err := c.Cancel("p-1"); err != nil {
		t.Fatal(err)
	}
	if len(host.requests) != 3 || string(host.requests[1].Body) != `{"delete":["p-1"]}` || string(host.requests[2].Body) != `{"prompt_id":"p-1"}` {
		t.Errorf("fallback requests = %+v", host.requests)
	}
}

func TestSubmitUploadsThenQueues(t *testing.T) {
	c, host := newClient(t, map[string][]*HTTPResponse{
		"POST /comfy/upload/image": {ok(`{"name": "orc-front.png", "subfolder": "orc"}`), ok(`{"name": "orc-back.png", "subfolder": "orc"}`)},
		"POST /comfy/prompt":       {ok(`{"prompt_id": "p-9"}`)},
	})

	id, err := c.Submit(yetiRequest())
	if err != nil || id != "p-9" {
		t.Fatalf("id = %q, %v", id, err)
	}

	var body struct {
		Prompt Prompt `json:"prompt"`
	}
	_ = json.Unmarshal(host.requests[2].Body, &body)
	if body.Prompt["image1"].Inputs["image"] != "orc/orc-front.png" || body.Prompt["image2"].Inputs["image"] != "orc/orc-back.png" {
		t.Errorf("prompt images: %+v %+v", body.Prompt["image1"], body.Prompt["image2"])
	}
}
