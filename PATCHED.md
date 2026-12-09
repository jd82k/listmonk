# knadh/listmonk master, patched

This branch is upstream's development branch `master` at [185b0a6f](https://github.com/knadh/listmonk/commit/185b0a6f) (newest release: v7.0.0-beta.3) with the fixes below.
It is rebuilt every day from upstream's `master`, so it is force-pushed; each fix also has a branch of its own.
Being unreleased code, listmonk runs its database migrations at every start (its version has "nightly" in it).

## Fixes

- [No captcha that runs on one's own server with a check of the browser, only ALTCHA's puzzle or hCaptcha's service](https://github.com/jd82k/listmonk/tree/feat/cap-captcha) (branch `feat/cap-captcha` at cc2e7b996164)
- [No bounce webhook for Resend, which keeps the Return-Path, so its bounces and complaints never reach listmonk](https://github.com/knadh/listmonk/issues/2827) (branch `feat/resend-bounces` at b7d48f076a12)
- [No notification when lists are created, updated or deleted, so a service keeping a copy of the lists has to keep polling them](https://github.com/jd82k/listmonk/tree/feat/list-webhooks) (branch `feat/list-webhooks` at b91340597b35)
- [No sending limits, priority or choice of campaigns or system emails for each SMTP server, only one sliding window for all of them](https://github.com/jd82k/listmonk/tree/feat/smtp-limits) (branch `feat/smtp-limits` at c1e4d45fe15c)
- [One default e-mail messenger, no limits or bounce settings for each messenger, and one set of bounce webhooks and mailboxes for all SMTP servers, so bounces cannot be told apart by account](https://github.com/jd82k/listmonk/tree/feat/channels) (branch `feat/channels` at 55ffd45af7df)
- [A vertical scrollbar beside the page title in the admin when the title is a pixel taller than its line](https://github.com/jd82k/listmonk/tree/fix/page-heading-scroll) (branch `fix/page-heading-scroll` at a07a9f23951b)
- [The admin's live error messages stop after a minute behind a proxy such as Nginx, which ends the silent event stream with 504](https://github.com/jd82k/listmonk/tree/fix/event-stream-keepalive) (branch `fix/event-stream-keepalive` at 8b1d6230e2ce)
- [No Mailjet or Mailtrap bounce webhooks: a channel takes their bounce, complaint and unsubscribe notifications (Mailjet with basic auth, Mailtrap signed); an unsubscribe with their own List-Unsubscribe header, which replaces listmonk's, leaves the campaign's lists](https://github.com/jd82k/listmonk/tree/feat/mailjet-mailtrap-bounces) (branch `feat/mailjet-mailtrap-bounces` at 45db7b92f133)
- [Subscribers and users whose e-mail was stored with a capital letter are not found by test messages, bounces, subscribing again or password resets](https://github.com/jd82k/listmonk/tree/fix/email-case) (branch `fix/email-case` at d7ea757b1c10)
- [Clicking the label or hint of a tag field (test e-mails, tags, from addresses, notification e-mails) removes its first tag](https://github.com/jd82k/listmonk/tree/fix/taginput-label) (branch `fix/taginput-label` at 0766cd6c54b7)

## Docker images

For linux/amd64 and linux/arm64, tagged `latest` and `7.0.0-beta.3-nightly.g185b0a6f-patched`:

- `ghcr.io/jd82k/listmonk`

Use them as the official images; see the official documentation for everything else.
