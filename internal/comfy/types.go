// Package comfy builds orc assets on a ComfyUI server: it picks a built-in
// workflow for the recipe, fills it in from the request, uploads the input
// images, queues the workflow and reads its outputs back.
//
// It compiles natively, so it is tested without WebAssembly; the plugin's
// main package adapts it to the orc SDK.
package comfy

import (
	"fmt"
)

// Request is the part of orc's generator request this package reads. Its JSON
// form matches the SDK's, so the plugin converts one into the other.
type Request struct {
	Node        string            `json:"node"`
	Recipe      string            `json:"recipe"`
	Model       string            `json:"model,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Prompt      string            `json:"prompt,omitempty"`
	Params      map[string]any    `json:"params,omitempty"`
	Inputs      []Input           `json:"inputs,omitempty"`
}

// Input is one thing an asset is built from.
type Input struct {
	Node       string            `json:"node"`
	Kind       string            `json:"kind"`
	Refs       []string          `json:"refs,omitempty"`
	Views      map[string]string `json:"views,omitempty"`
	Files      []File            `json:"files,omitempty"`
	EntityType string            `json:"entity_type,omitempty"`
	Prompt     string            `json:"prompt,omitempty"`
	Palette    []string          `json:"palette,omitempty"`
	Text       string            `json:"text,omitempty"`
}

// File describes a stored file.
type File struct {
	Ref       string `json:"ref"`
	Size      int64  `json:"size"`
	MediaType string `json:"media_type"`
}

func (in Input) file(ref string) (File, bool) {
	for _, f := range in.Files {
		if f.Ref == ref {
			return f, true
		}
	}

	return File{}, false
}

// Output is a file the workflow produced, already in orc's store.
type Output struct {
	Ref       string `json:"ref"`
	MediaType string `json:"media_type,omitempty"`
}

// Error codes, as the orc plugin protocol names them.
const (
	CodeInvalidInput = "invalid_input"
	CodeNotFound     = "not_found"
	CodeRejected     = "rejected"
	CodeUnavailable  = "unavailable"
	CodeInternal     = "internal"
)

// Error is an error with a protocol code. The plugin passes the code to orc:
// rejected, invalid_input and not_found from a poll end the job, so the next
// build submits it again.
type Error struct {
	Code      string
	Message   string
	Retryable bool
}

func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
