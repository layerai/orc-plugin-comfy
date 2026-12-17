# ORC plugin for ComfyUI

Builds [ORC](https://github.com/layerai/orc) assets on a [ComfyUI](https://github.com/comfyanonymous/ComfyUI)
server you run: on your own machine, or on a GPU server of your own. With ComfyUI on your machine,
generation is fully local: no account, no API key, and nothing leaves the machine.

The plugin ships built-in workflows made of core ComfyUI nodes only, so a stock ComfyUI install runs
them once it has the model files. It picks a workflow from each asset's recipe and inputs, fills in
the prompt, size, seed and models, uploads the input images, queues the workflow and stores what it
saves.

## Setup

1. Install and start ComfyUI. Locally it listens on `http://127.0.0.1:8188`:

   ```sh
   python main.py
   ```

   On a server, have it listen on the network (`python main.py --listen 0.0.0.0`) and put it behind
   your firewall or a proxy: ComfyUI itself has no authentication.

2. Download the model files of the workflows you use (below) into ComfyUI's `models/` folders.

3. Declare the plugin and route recipes to it in `project.yaml`:

   ```yaml
   plugins:
     comfy: { source: layerai/orc-plugin-comfy, version: "~> 0.1" }
   routes:
     generate:
       "image.*": comfy
       "video.image_to_video": comfy
   ```

4. Run `orc init`. It asks you to approve the server's host, which is the only host the plugin may
   call. Pointing `server` at another host later asks again.

## Recipes and workflows

| Recipe | Workflow | When |
| --- | --- | --- |
| `image.*` | `text_to_image` | The asset has no input images |
| `image.*` | `edit` | The asset has input images: up to three are references |
| `image.*` | `image_to_image` | Only when an annotation picks it: redraws the first input image |
| `video.image_to_video` | `image_to_video` | Animates the first input image |
| `video.text_to_video` | `text_to_video` | Video from the prompt alone |

Audio and 3D recipes are not supported; route them to another plugin.

Input images are, in order: the outputs of upstream assets (`from`), material files, then the views
of entities (`front` first) and their reference files. ComfyUI loads PNG, JPEG and WebP, so other
files, such as an SVG logo, are skipped.

The prompt is the asset's `prompt`, then each entity's `prompt`, a brand's palette as
`brand colors #1B3A5C, ...`, and copy text as `the text "..."`, joined into sentences.

### Model files

| Workflow | Model | Files, and the `models/` folder each goes in |
| --- | --- | --- |
| `text_to_image`, `image_to_image` | Z-Image Turbo | `z_image_turbo_bf16.safetensors` (`diffusion_models`), `qwen_3_4b.safetensors` (`text_encoders`), `ae.safetensors` (`vae`), from [Comfy-Org/z_image_turbo](https://huggingface.co/Comfy-Org/z_image_turbo/tree/main/split_files) |
| `edit` | Qwen-Image-Edit 2511 | `qwen_image_edit_2511_fp8mixed.safetensors` (`diffusion_models`) from [Comfy-Org/Qwen-Image-Edit_ComfyUI](https://huggingface.co/Comfy-Org/Qwen-Image-Edit_ComfyUI/tree/main/split_files), `qwen_2.5_vl_7b_fp8_scaled.safetensors` (`text_encoders`) and `qwen_image_vae.safetensors` (`vae`) from [Comfy-Org/Qwen-Image_ComfyUI](https://huggingface.co/Comfy-Org/Qwen-Image_ComfyUI/tree/main/split_files) |
| `image_to_video`, `text_to_video` | Wan 2.2 TI2V 5B | `wan2.2_ti2v_5B_fp16.safetensors` (`diffusion_models`) and `wan2.2_vae.safetensors` (`vae`) from [Comfy-Org/Wan_2.2_ComfyUI_Repackaged](https://huggingface.co/Comfy-Org/Wan_2.2_ComfyUI_Repackaged/tree/main/split_files), `umt5_xxl_fp8_e4m3fn_scaled.safetensors` (`text_encoders`) from [Comfy-Org/Wan_2.1_ComfyUI_repackaged](https://huggingface.co/Comfy-Org/Wan_2.1_ComfyUI_repackaged/tree/main/split_files) |

These match ComfyUI's own templates for the same models. When a file is missing, the build fails
with ComfyUI's message naming it.

## Choosing models

Each workflow loads a diffusion model, a text encoder and a VAE. Highest first:

1. The asset's annotations: `comfy.org/diffusion_model`, `comfy.org/text_encoder`, `comfy.org/vae`.
2. The route's `model`, for the diffusion model.
3. The plugin's `config.models`, per workflow.
4. The defaults above.

A file must be one the workflow's model family can load: a fine-tune of Z-Image for the image
workflows, for example.

```yaml
plugins:
  comfy:
    source: layerai/orc-plugin-comfy
    version: "~> 0.1"
    config:
      models:
        edit: { diffusion_model: qwen_image_edit_2511_bf16.safetensors }
routes:
  generate:
    "image.*": comfy
    "image.key_art": { plugin: comfy, model: z_image_turbo_finetune.safetensors }
```

```yaml
version: orc/v1
kind: Asset
name: background
recipe: image.background
prompt: a snowy festival square at night
annotations:
  comfy.org/workflow: image_to_image
  comfy.org/diffusion_model: my_z_image_finetune.safetensors
```

The plugin reads only `comfy.org/` annotations, and orc sends it only those: an asset can carry
annotations for other generators too, and only a `comfy.org/` change rebuilds what this plugin
built. An unknown `comfy.org/` annotation fails the build, since it is likely a typo.

## Parameters

Other fields of an asset are parameters:

| Parameter | Meaning |
| --- | --- |
| `aspect_ratio` | Like `16:9`, at the workflow's default area |
| `width`, `height` | Pixels, rounded to 16 for images and 32 for video |
| `seed` | The sampling seed. Without one, the seed is derived from the asset's node ID, so a rebuild samples the same noise |
| `steps`, `cfg` | Sampler steps and guidance |
| `sampler`, `scheduler` | ComfyUI sampler and scheduler names |
| `negative_prompt` | What to avoid. Z-Image Turbo samples at `cfg: 1`, where it has no effect |
| `count` | Outputs per asset, 1 to 16 |
| `strength` | How far `image_to_image` departs from its input, 0 to 1 (0.65 by default) |
| `duration` | Video length, like `5s`, at `fps` (24 by default); or `frames`. Wan makes 4n+1 frames |

Defaults: images are 1024x1024; `edit` follows the first input image's aspect unless a size is
given; video is 1280x704, 121 frames (5 seconds).

## Config

| Key | Meaning |
| --- | --- |
| `server` | ComfyUI's URL, `http://127.0.0.1:8188` by default. A path is kept, for a server behind a proxy |
| `credential` | `true` to send the `comfy` credential as a bearer token, for a proxy that wants one. Set it with `ORC_CREDENTIAL_COMFY` |
| `models` | Model files per workflow, as above |

## How a build runs

For each asset, the plugin uploads its input images to ComfyUI's `input/orc` folder (named by
content, so the same image is stored once), queues the workflow, and returns the prompt ID as the
job. orc polls it: the plugin reads `/history`, and once the prompt is done has orc download each
saved file from `/view` into its store. Outputs land in ComfyUI's `output/orc/` too, named by node.

A prompt ComfyUI refuses or fails to run ends the job, and the next build submits it again. If the
server restarts while a prompt is queued, the next poll finds it gone and the asset is built again.
Canceling uses ComfyUI's jobs API, or dequeues and interrupts the prompt on older servers.

## Development

```sh
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
go test ./...
```

`go test ./...` includes an end-to-end test that builds the plugin and runs `orc init`, `orc build`
and `orc plan` against a fake ComfyUI server. The workflows are in
[`internal/comfy/workflows`](internal/comfy/workflows), in ComfyUI's API format: load one in
ComfyUI to try it by hand.

The plugin needs an orc with asset annotations, multipart uploads and a describe that reads the
config, which no release has yet: until one does, build orc from `main`. `go.mod` pins the
end-to-end test's orc to a commit on `main`.

## License

[Apache License 2.0](LICENSE).
