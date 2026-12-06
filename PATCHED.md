# knadh/listmonk v6.2.0, patched

This branch is the official release [v6.2.0](https://github.com/knadh/listmonk/releases/tag/v6.2.0) with the fixes below, which the release does not have yet.
It is rebuilt every day from the latest release, so it is force-pushed; each fix also has a branch of its own.

## Fixes

- [No captcha that runs on one's own server with a check of the browser, only ALTCHA's puzzle or hCaptcha's service](https://github.com/jd82k/listmonk/tree/feat/cap-captcha) (branch `fork/cap-captcha-v6.2.0` at 080280ab5703)
- [No bounce webhook for Resend, which keeps the Return-Path, so its bounces and complaints never reach listmonk](https://github.com/knadh/listmonk/issues/2827) (branch `fork/resend-bounces-v6.2.0` at 73d7d9cad494)
- [No notification when lists are created, updated or deleted, so a service keeping a copy of the lists has to keep polling them](https://github.com/jd82k/listmonk/tree/feat/list-webhooks) (branch `fork/list-webhooks-v6.2.0` at 844dfa71343e)

## Docker images

For linux/amd64 and linux/arm64, tagged `latest` and `6.2.0-patched`:

- `ghcr.io/jd82k/listmonk`

Use them as the official images; see the official documentation for everything else.
