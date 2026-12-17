# Contributing to the ORC plugin for ComfyUI

This repository follows the [ORC contributing guide](https://github.com/layerai/orc/blob/main/CONTRIBUTING.md):
the same Code of Conduct, pull request process and [DCO](https://developercertificate.org/) sign-off
(`git commit -s`). What is specific here:

- Built-in workflows use core ComfyUI nodes only, so they run on a stock install. A workflow that
  needs a custom node does not belong here.
- A workflow change changes what the plugin builds, so it comes with a version bump: orc identifies
  a release by its checksum, and every asset it built goes stale.
- Never commit model files, server addresses or tokens.
- Problems with ComfyUI itself go to the ComfyUI project; problems with this plugin go to this
  repository's issues.

## License

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](LICENSE).
