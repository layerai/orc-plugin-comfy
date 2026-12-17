//go:build wasip1

// Command orc-plugin-comfy is the ORC plugin for ComfyUI. It builds assets
// on a ComfyUI server the user runs, on their own machine or on a server of
// their own, with built-in workflows of core ComfyUI nodes. Every request
// goes through orc, which allows only the configured server's host.
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
package main

import (
	"encoding/json"
	"errors"

	"github.com/layerai/orc/sdk"

	"github.com/layerai/orc-plugin-comfy/internal/comfy"
)

// Version is this plugin's version.
const Version = "0.0.0" // x-release-please-version

func init() {
	sdk.Register(sdk.Plugin{
		Description: sdk.Description{
			Name:    "comfy",
			Version: Version,
			Types:   []string{"generator"},
			Generator: &sdk.GeneratorInfo{
				Recipes:     comfy.Recipes,
				Annotations: []string{comfy.AnnotationDomain},
			},
			Config: configSchema,
		},
		Generator: generator{},
		Describe:  describe,
	})
}

func main() {}

var configSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"server":     map[string]any{"type": "string", "description": "The ComfyUI server's URL, " + comfy.DefaultServer + " by default; orc asks to approve its host"},
		"credential": map[string]any{"type": "boolean", "description": "Send the comfy credential as a bearer token, for a server behind a proxy that wants one"},
		"models":     map[string]any{"type": "object", "description": "Model files per built-in workflow ({edit: {diffusion_model: ...}}), instead of the defaults"},
	},
}

// describe asks for the configured server's host, and for the credential
// when the config says the server wants one.
func describe(d *sdk.Description) error {
	cfg, err := comfy.ParseConfig(sdk.Config)
	if err != nil {
		return toSDK(err)
	}

	d.Permissions.Hosts = append(d.Permissions.Hosts, cfg.Server.Hostname())
	if cfg.Credential != "" {
		d.Permissions.Credentials = append(d.Permissions.Credentials, sdk.Credential{
			Name:        comfy.CredentialName,
			Description: "A token for the ComfyUI server, sent as a bearer token",
		})
	}

	return nil
}

func client() (*comfy.Client, error) {
	cfg, err := comfy.ParseConfig(sdk.Config)
	if err != nil {
		return nil, toSDK(err)
	}

	return &comfy.Client{Host: host{}, Config: cfg}, nil
}

// ---- Generator ----

type generator struct{}

func (generator) Submit(req sdk.Request) (*sdk.Submission, error) {
	c, err := client()
	if err != nil {
		return nil, err
	}

	// The request types share their JSON form.
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var r comfy.Request
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}

	job, err := c.Submit(r)
	if err != nil {
		return nil, toSDK(err)
	}
	sdk.Log("info", "queued "+req.Node+" as prompt "+job)

	return &sdk.Submission{Job: job}, nil
}

func (generator) Poll(job string) (*sdk.Status, error) {
	c, err := client()
	if err != nil {
		return nil, err
	}

	status, err := c.Poll(job)
	if err != nil {
		return nil, toSDK(err)
	}
	if !status.Done {
		return sdk.Running(0, 1500), nil
	}

	outputs := make([]sdk.Output, 0, len(status.Outputs))
	for _, o := range status.Outputs {
		outputs = append(outputs, sdk.Output{Ref: o.Ref, MediaType: o.MediaType})
	}

	return sdk.Done(outputs...), nil
}

func (generator) Cancel(job string) error {
	c, err := client()
	if err != nil {
		return err
	}

	return toSDK(c.Cancel(job))
}

// ---- Host ----

// host sends the client's requests through orc.
type host struct{}

func (host) HTTP(req comfy.HTTPRequest) (*comfy.HTTPResponse, error) {
	out := sdk.HTTPRequest{Method: req.Method, URL: req.URL, Headers: req.Headers, Body: req.Body, Credential: req.Credential}
	if req.Multipart != nil {
		form := &sdk.Multipart{Fields: req.Multipart.Fields}
		for _, f := range req.Multipart.Files {
			form.Files = append(form.Files, sdk.MultipartFile{Field: f.Field, Filename: f.Filename, Ref: f.Ref, MediaType: f.MediaType})
		}
		out.Multipart = form
	}

	resp, err := sdk.HTTP(out)
	if err != nil {
		return nil, fromSDK(err)
	}

	return &comfy.HTTPResponse{Status: resp.Status, Body: resp.Body}, nil
}

func (host) StoreFetch(url, credential string) (string, string, error) {
	stored, err := sdk.StoreFetch(url, credential)
	if err != nil {
		return "", "", fromSDK(err)
	}

	return stored.Ref, stored.MediaType, nil
}

// ---- Errors ----

func fromSDK(err error) error {
	var e *sdk.Error
	if errors.As(err, &e) {
		return &comfy.Error{Code: e.Code, Message: e.Message, Retryable: e.Retryable}
	}

	return err
}

func toSDK(err error) error {
	var e *comfy.Error
	if errors.As(err, &e) {
		return &sdk.Error{Code: e.Code, Message: e.Message, Retryable: e.Retryable}
	}

	return err
}
