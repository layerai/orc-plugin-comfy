package comfy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
)

// ---- Host ----

// HTTPRequest is a request the plugin sends through orc. Multipart streams
// stored files as a form; Credential names the approved credential orc adds.
type HTTPRequest struct {
	Method     string
	URL        string
	Headers    map[string]string
	Body       []byte
	Multipart  *Multipart
	Credential string
}

// Multipart is a multipart/form-data body of text fields and stored files.
type Multipart struct {
	Fields map[string]string
	Files  []MultipartFile
}

// MultipartFile is one stored file in a form.
type MultipartFile struct {
	Field, Filename, Ref, MediaType string
}

// HTTPResponse is a response's status and body.
type HTTPResponse struct {
	Status int
	Body   []byte
}

// Host is what orc does for the plugin: HTTP requests within the approved
// hosts, and downloads straight into its store.
type Host interface {
	HTTP(req HTTPRequest) (*HTTPResponse, error)
	StoreFetch(url, credential string) (ref, mediaType string, err error)
}

// ---- Config ----

// CredentialName is the credential the plugin asks for when config.credential
// is set, for a server behind a proxy that wants a bearer token.
const CredentialName = "comfy"

// DefaultServer is where ComfyUI listens when started without options.
const DefaultServer = "http://127.0.0.1:8188"

// Config is the plugin's config block.
type Config struct {
	// Server is ComfyUI's base URL, which may carry a path behind a proxy.
	Server *url.URL

	// Credential is CredentialName when requests carry a token.
	Credential string

	// Models overrides the model files of built-in workflows, by workflow.
	Models map[string]Models
}

// ParseConfig reads the config through get, which returns a config value
// as the SDK does: strings as is, everything else as JSON.
func ParseConfig(get func(key string) (string, bool)) (Config, error) {
	cfg := Config{}

	raw, _ := get("server")
	if raw == "" {
		raw = DefaultServer
	}
	server, err := ParseServer(raw)
	if err != nil {
		return cfg, err
	}
	cfg.Server = server

	if v, ok := get("credential"); ok && v != "" && v != "false" {
		if v != "true" {
			return cfg, errorf(CodeInvalidInput, "config.credential must be true or false, got %s", v)
		}
		cfg.Credential = CredentialName
	}

	if v, ok := get("models"); ok && v != "" {
		if err := json.Unmarshal([]byte(v), &cfg.Models); err != nil {
			return cfg, errorf(CodeInvalidInput, "config.models must map workflow names to {diffusion_model, text_encoder, vae}: %v", err)
		}
		for name := range cfg.Models {
			if _, ok := Workflows[name]; !ok {
				return cfg, errorf(CodeInvalidInput, "config.models names %q, which is not a built-in workflow (%s)", name, strings.Join(workflowNames(), ", "))
			}
		}
	}

	return cfg, nil
}

// ParseServer checks a ComfyUI server URL: http or https, a host, and
// nothing after the path.
func ParseServer(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errorf(CodeInvalidInput, "config.server must be an http(s) URL of a ComfyUI server, like %s, got %q", DefaultServer, raw)
	}
	u.Path = strings.TrimSuffix(u.Path, "/")

	return u, nil
}

// ---- Client ----

// Client builds assets on one ComfyUI server.
type Client struct {
	Host   Host
	Config Config
}

func (c *Client) url(p string, query url.Values) string {
	u := *c.Config.Server
	u.Path = strings.TrimSuffix(u.Path, "/") + p
	u.RawQuery = query.Encode()

	return u.String()
}

func (c *Client) do(req HTTPRequest) (*HTTPResponse, error) {
	req.Credential = c.Config.Credential

	resp, err := c.Host.HTTP(req)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Code == CodeUnavailable {
			return nil, &Error{Code: e.Code, Message: fmt.Sprintf("%s; is ComfyUI running at %s?", e.Message, c.Config.Server), Retryable: e.Retryable}
		}
		return nil, err
	}

	return resp, nil
}

func (c *Client) json(method, p string, body, out any) (*HTTPResponse, error) {
	req := HTTPRequest{Method: method, URL: c.url(p, nil), Headers: map[string]string{"Accept": "application/json"}}
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		req.Body = data
		req.Headers["Content-Type"] = "application/json"
	}

	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if out != nil && resp.Status >= 200 && resp.Status < 300 && len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return nil, errorf(CodeUnavailable, "%s %s: reading the reply: %v", method, p, err)
		}
	}

	return resp, nil
}

func statusError(method, p string, resp *HTTPResponse) *Error {
	e := errorf(CodeUnavailable, "%s %s returned %d: %s", method, p, resp.Status, truncate(string(resp.Body), 300))
	switch {
	case resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
		e.Code = CodeInvalidInput
		e.Message += " (set config.credential and the comfy credential for a server that wants a token)"
	case resp.Status >= 500 || resp.Status == http.StatusTooManyRequests:
		e.Retryable = true
	}

	return e
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}

	return s[:n] + "..."
}

// Upload sends a stored image to ComfyUI's input folder and returns the
// name LoadImage loads it by. The file is named by its content, so the same
// image is stored once however often it is uploaded.
func (c *Client) Upload(img Image) (string, error) {
	digest := strings.TrimPrefix(img.Ref, "sha256:")
	if len(digest) > 16 {
		digest = digest[:16]
	}
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}[img.MediaType]

	resp, err := c.do(HTTPRequest{
		Method: http.MethodPost,
		URL:    c.url("/upload/image", nil),
		Multipart: &Multipart{
			Fields: map[string]string{"type": "input", "subfolder": "orc", "overwrite": "true"},
			Files:  []MultipartFile{{Field: "image", Filename: "orc-" + digest + ext, Ref: img.Ref, MediaType: img.MediaType}},
		},
	})
	if err != nil {
		return "", err
	}
	if resp.Status != http.StatusOK {
		return "", statusError(http.MethodPost, "/upload/image", resp)
	}

	var uploaded struct {
		Name      string `json:"name"`
		Subfolder string `json:"subfolder"`
	}
	if err := json.Unmarshal(resp.Body, &uploaded); err != nil || uploaded.Name == "" {
		return "", errorf(CodeUnavailable, "POST /upload/image: an unexpected reply: %s", truncate(string(resp.Body), 300))
	}
	if uploaded.Subfolder == "" {
		return uploaded.Name, nil
	}

	return path.Join(uploaded.Subfolder, uploaded.Name), nil
}

// ClientID identifies orc's prompts in ComfyUI's queue.
const ClientID = "orc"

// Queue queues a prompt and returns its ID.
func (c *Client) Queue(p Prompt) (string, error) {
	var reply struct {
		PromptID string `json:"prompt_id"`
	}
	resp, err := c.json(http.MethodPost, "/prompt", map[string]any{"prompt": p, "client_id": ClientID}, &reply)
	if err != nil {
		return "", err
	}

	if resp.Status == http.StatusBadRequest {
		return "", promptError(resp.Body)
	}
	if resp.Status != http.StatusOK {
		return "", statusError(http.MethodPost, "/prompt", resp)
	}
	if reply.PromptID == "" {
		return "", errorf(CodeUnavailable, "POST /prompt: no prompt_id in the reply: %s", truncate(string(resp.Body), 300))
	}

	return reply.PromptID, nil
}

// promptError explains a prompt ComfyUI refused, usually a model file it
// does not have.
func promptError(body []byte) *Error {
	var reply struct {
		Error struct {
			Message string `json:"message"`
			Details string `json:"details"`
		} `json:"error"`
		NodeErrors map[string]struct {
			ClassType string `json:"class_type"`
			Errors    []struct {
				Message string `json:"message"`
				Details string `json:"details"`
			} `json:"errors"`
		} `json:"node_errors"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return errorf(CodeInvalidInput, "ComfyUI refused the workflow: %s", truncate(string(body), 300))
	}

	msg := "ComfyUI refused the workflow: " + reply.Error.Message
	if reply.Error.Details != "" {
		msg += " (" + reply.Error.Details + ")"
	}

	ids := make([]string, 0, len(reply.NodeErrors))
	for id := range reply.NodeErrors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ne := reply.NodeErrors[id]
		for _, e := range ne.Errors {
			msg += fmt.Sprintf("; %s (%s): %s", id, ne.ClassType, e.Message)
			if e.Details != "" {
				msg += ": " + e.Details
			}
		}
	}
	if strings.Contains(msg, "not in list") {
		msg += ". A model file the workflow loads is missing on the server: see the plugin's README for the files each workflow needs, or pick others with comfy.org annotations or config.models"
	}

	return errorf(CodeInvalidInput, "%s", msg)
}

// Status is where a queued prompt is.
type Status struct {
	Done    bool
	Outputs []Output
}

type historyEntry struct {
	Outputs map[string]map[string]json.RawMessage `json:"outputs"`
	Status  *struct {
		StatusStr string              `json:"status_str"`
		Completed bool                `json:"completed"`
		Messages  [][]json.RawMessage `json:"messages"`
	} `json:"status"`
}

type savedFile struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

// Poll reports on a queued prompt, and downloads its outputs into orc's
// store once it is done.
func (c *Client) Poll(id string) (*Status, error) {
	entry, err := c.history(id)
	if err != nil {
		return nil, err
	}

	if entry == nil {
		queued, err := c.queued(id)
		if err != nil {
			return nil, err
		}
		if queued {
			return &Status{}, nil
		}

		// It may have finished between the two reads.
		if entry, err = c.history(id); err != nil {
			return nil, err
		}
		if entry == nil {
			return nil, errorf(CodeNotFound, "ComfyUI at %s does not know prompt %s: the server restarted or its history was cleared", c.Config.Server, id)
		}
	}

	if entry.Status != nil && entry.Status.StatusStr == "error" {
		return nil, errorf(CodeRejected, "ComfyUI could not run prompt %s: %s", id, executionError(entry))
	}
	if entry.Status != nil && !entry.Status.Completed {
		return &Status{}, nil
	}

	files, err := savedFiles(entry)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errorf(CodeRejected, "prompt %s finished without saving a file", id)
	}

	outputs := make([]Output, 0, len(files))
	for _, f := range files {
		ref, mediaType, err := c.Host.StoreFetch(c.url("/view", url.Values{"filename": {f.Filename}, "subfolder": {f.Subfolder}, "type": {f.Type}}), c.Config.Credential)
		if err != nil {
			return nil, err
		}
		if guessed := mediaTypeOf(f.Filename); guessed != "" {
			mediaType = guessed
		}
		outputs = append(outputs, Output{Ref: ref, MediaType: mediaType})
	}

	return &Status{Done: true, Outputs: outputs}, nil
}

func (c *Client) history(id string) (*historyEntry, error) {
	p := "/history/" + url.PathEscape(id)

	var history map[string]historyEntry
	resp, err := c.json(http.MethodGet, p, nil, &history)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, statusError(http.MethodGet, p, resp)
	}

	entry, ok := history[id]
	if !ok {
		return nil, nil
	}

	return &entry, nil
}

// queued reports whether a prompt is running or waiting in the queue. Each
// queue item is [number, prompt_id, prompt, extra_data, outputs].
func (c *Client) queued(id string) (bool, error) {
	var queue struct {
		Running []json.RawMessage `json:"queue_running"`
		Pending []json.RawMessage `json:"queue_pending"`
	}
	resp, err := c.json(http.MethodGet, "/queue", nil, &queue)
	if err != nil {
		return false, err
	}
	if resp.Status != http.StatusOK {
		return false, statusError(http.MethodGet, "/queue", resp)
	}

	for _, item := range append(queue.Running, queue.Pending...) {
		var fields []json.RawMessage
		if json.Unmarshal(item, &fields) != nil || len(fields) < 2 {
			continue
		}
		var promptID string
		if json.Unmarshal(fields[1], &promptID) == nil && promptID == id {
			return true, nil
		}
	}

	return false, nil
}

// savedFiles lists what the workflow's save node saved to the output folder.
func savedFiles(entry *historyEntry) ([]savedFile, error) {
	save, ok := entry.Outputs["save"]
	if !ok {
		return nil, nil
	}

	var files []savedFile
	for _, key := range []string{"images", "videos", "gifs"} {
		raw, ok := save[key]
		if !ok {
			continue
		}
		var list []savedFile
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, errorf(CodeUnavailable, "reading the outputs of the save node: %v", err)
		}
		for _, f := range list {
			if f.Type == "output" && f.Filename != "" {
				files = append(files, f)
			}
		}
	}

	return files, nil
}

// executionError is the message of a failed prompt's execution_error, or
// says it was interrupted.
func executionError(entry *historyEntry) string {
	for _, m := range entry.Status.Messages {
		if len(m) != 2 {
			continue
		}
		var event string
		_ = json.Unmarshal(m[0], &event)

		var data struct {
			NodeID           string `json:"node_id"`
			NodeType         string `json:"node_type"`
			ExceptionMessage string `json:"exception_message"`
		}
		_ = json.Unmarshal(m[1], &data)

		switch event {
		case "execution_error":
			return fmt.Sprintf("%s (%s): %s", data.NodeID, data.NodeType, strings.TrimSpace(data.ExceptionMessage))
		case "execution_interrupted":
			return "it was interrupted"
		}
	}

	return "it failed without an error message"
}

func mediaTypeOf(filename string) string {
	return map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".gif":  "image/gif",
		".mp4":  "video/mp4",
		".webm": "video/webm",
		".mov":  "video/quicktime",
		".mkv":  "video/x-matroska",
	}[strings.ToLower(path.Ext(filename))]
}

// Cancel stops a prompt, running or waiting. Servers with the jobs API
// cancel by ID; older ones dequeue it and interrupt it if it is running.
func (c *Client) Cancel(id string) error {
	resp, err := c.json(http.MethodPost, "/api/jobs/"+url.PathEscape(id)+"/cancel", nil, nil)
	if err != nil {
		return err
	}
	if resp.Status == http.StatusOK {
		return nil
	}
	if resp.Status != http.StatusNotFound && resp.Status != http.StatusMethodNotAllowed {
		return statusError(http.MethodPost, "/api/jobs/"+id+"/cancel", resp)
	}

	for _, call := range []struct {
		path string
		body any
	}{
		{"/queue", map[string]any{"delete": []string{id}}},
		{"/interrupt", map[string]any{"prompt_id": id}},
	} {
		resp, err := c.json(http.MethodPost, call.path, call.body, nil)
		if err != nil {
			return err
		}
		if resp.Status != http.StatusOK {
			return statusError(http.MethodPost, call.path, resp)
		}
	}

	return nil
}

// ---- Generator ----

// Submit uploads a request's input images and queues its workflow,
// returning the prompt ID as the job.
func (c *Client) Submit(req Request) (string, error) {
	w, images, err := Choose(req)
	if err != nil {
		return "", err
	}

	uploaded := make([]string, 0, len(images))
	for _, img := range images {
		name, err := c.Upload(img)
		if err != nil {
			return "", err
		}
		uploaded = append(uploaded, name)
	}

	p, err := Fill(w, req, c.Config.Models, uploaded)
	if err != nil {
		return "", err
	}

	return c.Queue(p)
}
