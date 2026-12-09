# Bounce processing

Enable bounce processing in Settings -> Bounces, which also sets what happens after a number of soft bounces, hard bounces and complaints. Each SMTP server (Settings -> SMTP) and messenger (Settings -> Messengers) has a *Bounces* section with its own switch. A channel's bounces come back through its webhook URL, its bounce mailbox, or both. Each bounce records the channel it came back for. Bounces posted to the bounce API record `API`.

## Bounce mailbox
Turn on *Enable bounce mailbox* in a channel's Bounces section and fill in a POP or IMAP mailbox. listmonk scans it at its *Scan interval* (at least `1m`) for bounce e-mails. For IMAP, set the folder to scan (`INBOX` if empty). Several channels can share a mailbox: it is scanned once, with the first channel's settings, and its bounces record all of their names.

Bounces must come back to that mailbox. On an SMTP server, set *Return address* to the mailbox's address: it becomes the envelope sender (`Return-Path`) of the messages the server sends. A `Return-Path` header on a message, for instance in Settings -> SMTP -> Custom headers, wins over it:

```
[
	{"Return-Path": "your-bounce-inbox@site.com"}
]

```

Some mail servers may also return the bounce to the `Reply-To` address, which can also be added to the header settings.

listmonk takes only bounces of its own messages from the mailbox, records them and deletes them. A bounce is one of listmonk's when it is a delivery or feedback report (`multipart/report`) whose returned copy of the message carries the `X-Listmonk-Campaign` or `X-Listmonk-Subscriber` header, or a message sent with an empty envelope sender (`Return-Path: <>`, or from `MAILER-DAEMON` or `postmaster`) whose text carries that header. Every other message is left as it is and is not downloaded again: mail for people, bounces of other programs' messages, a person forwarding a listmonk message and its bounces, and listmonk bounces it cannot parse. The mailbox can therefore be one that people or other programs also use. Campaign messages and opt-in confirmations carry these headers; transactional messages do not, so their bounces are left in the mailbox, and so are bounces whose copy of the message lost the headers.

With IMAP, the messages left are not marked read. A server without `UIDPLUS` keeps the bounces flagged deleted until a mail client or the server expunges them, since a plain `EXPUNGE` would also remove the messages people flagged deleted.

With POP, the server must support `UIDL` and `TOP`. listmonk downloads messages with `TOP`, which servers do not count as reading them, but a POP server's own settings may still act on downloaded mail, such as archiving it. For a mailbox people also read, use IMAP.

### Bounce classification
listmonk applies a series of heuristics looking for keywords in the bounced mail body to guess if it is a 'soft' bounce or a 'hard' bounce. For instance, 4.x.x and 5.x.x error status codes, common strings such as "mailbox not found" etc. Content/media errors (`5.6.x`, including SMTPUTF8 failures) are treated as 'soft' to avoid blocklisting recipients by default for message compatibility issues. If none of the heuristics match, then the bounce mail is considered to be 'soft' by default.

## Webhook API
The bounce webhook API can be used to record bounce events with custom scripting. This could be by reading a mailbox, a database, or mail server logs.

| Method | Endpoint         | Description            |
| ------ | ---------------- | ---------------------- |
| `POST` | /webhooks/bounce | Record a bounce event. |


| Name            | Type   | Required | Description                                                                          |
| --------------- | ------ | -------- | ------------------------------------------------------------------------------------ |
| subscriber_uuid | string |          | The UUID of the subscriber. Either this or `email` is required.                      |
| email           | string |          | The e-mail of the subscriber. Either this or `subscriber_uuid` is required.          |
| campaign_uuid   | string |          | UUID of the campaign for which the bounce happened.                                  |
| source          | string | Yes      | A string indicating the source, eg: `api`, `my_script` etc.                          |
| type            | string | Yes      | `hard` or `soft` bounce. Currently, this has no effect on how the bounce is treated. |
| meta            | string |          | An optional escaped JSON string with arbitrary metadata about the bounce event.      |
 

```shell
curl -u 'api_username:access_token' -X POST 'http://localhost:9000/webhooks/bounce' \
	-H "Content-Type: application/json" \
	--data '{"email": "user1@mail.com", "campaign_uuid": "9f86b50d-5711-41c8-ab03-bc91c43d711b", "source": "api", "type": "hard", "meta": "{\"additional\": \"info\"}}'

```

## Provider webhooks
listmonk receives bounce notifications from the providers below. Choose the provider in an SMTP server's or messenger's Bounces section, fill in what it needs, and enter the channel's *Bounce webhook URL* in the provider's webhook settings. The URL is `https://listmonk.yoursite.com/webhooks/channel/<channel UUID>`, shown with a copy button once the channel is saved. Each account of a provider gets its own channel, URL and secret. Turn on *Enable bounce webhooks* in Settings -> Bounces too.

A notification that fails its signature check gets `400` and a log line that names the channel. The URL of a channel that does not exist, is disabled, or has bounces or its provider off gets `404`.

| Provider                               | Needs                                         | More info                                                                                                             |
|:---------------------------------------|:----------------------------------------------|:----------------------------------------------------------------------------------------------------------------------|
| Amazon (AWS) SES                       | Allowed SNS topic ARNs                        | See below                                                                                                             |
| Azure Communication Services (ACS)     | Shared secret, optional header name           | See below                                                                                                             |
| Sendgrid / Twilio Signed event webhook | Verification key (base64 ECDSA public key)    | [More info](https://docs.sendgrid.com/for-developers/tracking-events/getting-started-event-webhook-security-features) |
| Postmark webhook                       | Basic auth username and password              | [More info](https://postmarkapp.com/developer/webhooks/webhooks-overview)                                             |
| Forward Email webhook                  | Webhook signature key                         | [More info](https://forwardemail.net/en/faq#do-you-support-bounce-webhooks)                                           |
| Lettermint webhook                     | Webhook secret                                | [More info](https://lettermint.co/knowledge-base/guides/send-newsletter-with-listmonk)                                |
| Resend webhook                         | Signing secret (`whsec_...`)                  | See below                                                                                                             |
| Mailgun webhook                        | HTTP webhook signing key                      | See below                                                                                                             |
| Mailjet event webhook                  | Basic auth username and password              | See below                                                                                                             |
| Mailtrap webhook                       | Signing secret                                | See below                                                                                                             |

## Amazon Simple Email Service (SES)

If using SES as your SMTP provider, automatic bounce processing is the recommended way to maintain your [sender reputation](https://docs.aws.amazon.com/ses/latest/dg/monitor-sender-reputation.html). The settings below are based on Amazon's [recommendations](https://docs.aws.amazon.com/ses/latest/dg/send-email-concepts-deliverability.html). Please note that your sending domain must be verified in SES before proceeding.

1. In listmonk settings, go to the "Bounces" tab and configure the following:
    - Enable bounce processing: `Enabled`
        - Soft:
            - Bounce count: `2`
            - Action: `None`
        - Hard:
            - Bounce count: `1`
            - Action: `Blocklist`
        - Complaint: 
            - Bounce count: `1`
            - Action: `Blocklist`
    - Enable bounce webhooks: `Enabled`
   In Settings -> SMTP, open the SES server's Bounces section, turn it on and choose the provider `Amazon SES`.
2. In the AWS console, go to [Simple Notification Service](https://console.aws.amazon.com/sns/) and create a new topic with the following settings:
    - Type: `Standard`
    - Name: `ses-bounces` (or any other name)

    Copy the topic ARN into "Allowed SNS topic ARNs" in the server's Bounces section (one ARN per line) and save before creating the subscription.

3. Create a new subscription to that topic with the following settings:
    - Protocol: `HTTPS`
    - Endpoint: the server's Bounce webhook URL, `https://listmonk.yoursite.com/webhooks/channel/<channel UUID>`
    - Enable raw message delivery: `Disabled` (unchecked)
4. SES will then make a request to your listmonk instance to confirm the subscription. After a page refresh, the subscription should have a status of "Confirmed". If not, your endpoint may be incorrect or not publicly accessible.
5. In the AWS console, go to [Simple Email Service](https://console.aws.amazon.com/ses/) and click "Identities" in the left sidebar.
6. Click your domain and go to the "Notifications" tab.
7. Next to "Feedback notifications", click "Edit".
8. For both "Bounce feedback" and "Complaint feedback", use the following settings:
    - SNS topic: `ses-bounces` (or whatever you named it)
    - Include original email headers: `Enabled` (checked)
9. Repeat steps 6-8 for any `Email address` identities you send from using listmonk
10. Bounce processing should now be working. You can test it with [SES simulator addresses](https://docs.aws.amazon.com/ses/latest/dg/send-an-email-from-console.html#send-email-simulator). Add them as subscribers, send them campaign previews, and ensure that the appropriate action was taken after the configured bounce count was reached.
    - Soft bounce: `ooto@simulator.amazonses.com`
    - Hard bounce: `bounce@simulator.amazonses.com`
    - Complaint: `complaint@simulator.amazonses.com`
11. You can optionally [disable email feedback forwarding](https://docs.aws.amazon.com/ses/latest/dg/monitor-sending-activity-using-notifications-email.html#monitor-sending-activity-using-notifications-email-disabling).

## Azure Communication Services (ACS)

If you use Azure Communication Services Email, listmonk can receive delivery report events from Azure Event Grid and turn them into bounces.

1. In listmonk settings, go to "Bounces" and turn on `Enable bounce processing` and `Enable bounce webhooks`. Then, in the ACS server's Bounces section in Settings -> SMTP, turn it on, choose the provider `Azure ACS`, and:
    - Set `Azure Event Grid Shared Secret`.
    - Optional: set `Azure Shared Secret Header Name` if you want listmonk to read the secret from a header (defaults to `X-Listmonk-Webhook-Secret`).
2. In listmonk settings, go to "SMTP" and use the `Azure ACS` quick preset to fill SMTP defaults.
3. In Azure, create an Event Grid subscription for your ACS Email events with:
    - Endpoint type: `Web Hook`
    - Endpoint URL: the server's Bounce webhook URL, `https://listmonk.yoursite.com/webhooks/channel/<channel UUID>`
      - If using query-param auth, append `?code=<your-shared-secret>`.
      - If using header auth, configure Event Grid to include the same secret in the header name configured in listmonk.
4. During subscription creation, Event Grid sends a subscription validation event. listmonk automatically returns `validationResponse` for this handshake.
5. Subscribe to `Microsoft.Communication.EmailDeliveryReportReceived` events. listmonk maps relevant statuses to bounce records.
6. Send test mail and verify bounces in listmonk.

## Resend

Resend keeps the Return-Path of the e-mails it sends, so bounces never reach a mailbox that listmonk could read. Instead, Resend reports them to a webhook.

1. In listmonk, turn on `Enable bounce processing` and `Enable bounce webhooks` in Settings -> Bounces. In the Resend server's Bounces section in Settings -> SMTP, turn it on, choose the provider `Resend`, save, and copy its Bounce webhook URL.
2. In Resend, go to "Webhooks", add an endpoint with that URL and the events `email.bounced` and `email.complained`, and copy its signing secret (it starts with `whsec_`).
3. Paste the secret into "Resend Webhook Signing Secret" in the server's Bounces section and save.
4. Send test mail to `bounced@resend.dev` and verify the bounce in listmonk.

A `Permanent` bounce is recorded as hard, a `Transient` or `Undetermined` one as soft, and a spam complaint as a complaint. Notifications signed more than 5 minutes earlier are refused.

## Mailgun

1. In listmonk, turn on `Enable bounce processing` and `Enable bounce webhooks` in Settings -> Bounces. In the Mailgun server's Bounces section in Settings -> SMTP, turn it on, choose the provider `Mailgun`, save, and copy its Bounce webhook URL.
2. In Mailgun, copy the "HTTP webhook signing key" from Settings -> API Security into "Mailgun HTTP webhook signing key" in the server's Bounces section, and save.
3. In Mailgun's webhooks for the sending domain, add the Bounce webhook URL for the webhook types `permanent_fail`, `temporary_fail` and `complained` (Permanent Failure, Temporary Failure and Spam Complaints).

A permanent failure is recorded as hard, a temporary one as soft, and a spam complaint as a complaint. Notifications signed more than 5 minutes earlier are refused.

## Mailjet

Mailjet replaces the Return-Path of the e-mails it sends with its own, so bounces never reach a mailbox that listmonk could read. It reports them to a webhook instead. Mailjet does not sign its notifications: the webhook URL carries basic auth credentials.

1. In listmonk, turn on `Enable bounce processing` and `Enable bounce webhooks` in Settings -> Bounces. In the Mailjet server's Bounces section in Settings -> SMTP, turn it on, choose the provider `Mailjet`, make up a username and a long random password and enter them, save, and copy its Bounce webhook URL.
2. In Mailjet's event notification (webhook) settings, set the URL of the events `Bounce`, `Spam` and `Unsubscribe` to the Bounce webhook URL with the credentials in it: `https://username:password@listmonk.example.com/webhooks/channel/...`. A password with characters other than letters and digits must be percent-encoded in the URL.

A bounce that Mailjet marks `hard_bounce` is recorded as hard, any other as soft, and a spam complaint as a complaint. Blocked messages (ones that Mailjet did not send, often to an address that bounced before) are ignored. Grouped events (one request with several events) are taken too.

Mailjet puts its own `List-Unsubscribe` header in every e-mail, in place of listmonk's, and it cannot be turned off. A recipient who unsubscribes with their mail program's unsubscribe button (Gmail's, for one) unsubscribes at Mailjet, and listmonk hears of it only through the `Unsubscribe` event. listmonk puts the campaign's UUID in the `X-MJ-EventPayload` header of the campaign e-mails it sends through Mailjet, which Mailjet sends back in the event: listmonk then unsubscribes them from the campaign's lists, as its own unsubscribe link does. For an e-mail with no campaign (sent before this, not a campaign's, or of a campaign since deleted), it unsubscribes them from all their lists, as which lists cannot be known and Mailjet keeps sending to them. The unsubscribe link in the e-mail itself is still listmonk's.

## Mailtrap

Mailtrap replaces the Return-Path of the e-mails it sends with its own, so bounces never reach a mailbox that listmonk could read. It reports them to a webhook instead.

1. In listmonk, turn on `Enable bounce processing` and `Enable bounce webhooks` in Settings -> Bounces. In the Mailtrap server's Bounces section in Settings -> SMTP, turn it on, choose the provider `Mailtrap`, save, and copy its Bounce webhook URL.
2. In Mailtrap's webhook settings, create a webhook with that URL for the sending stream you use (Bulk or Transactional) and the events `Bounce`, `Soft Bounce`, `Spam` and `Unsubscribe`. Either payload format (JSON or JSON Lines) works.
3. Copy the webhook's signing secret into "Mailtrap webhook signing secret" in the server's Bounces section, and save.

A bounce is recorded as hard, a soft bounce as soft, and a spam complaint as a complaint. Rejected messages (to addresses already on Mailtrap's suppression list) are ignored.

On the Bulk stream, Mailtrap puts its own `List-Unsubscribe` header in the e-mails. A recipient who unsubscribes with their mail program's unsubscribe button unsubscribes at Mailtrap, from all mail of the sending domain, and Mailtrap rejects later e-mails to them. On its `Unsubscribe` event, listmonk unsubscribes them from the campaign's lists, which it puts in the `X-MT-Custom-Variables` header of the campaign e-mails it sends through Mailtrap, or from all their lists for an e-mail with no campaign.

## Exporting bounces

Bounces can be exported via the JSON API:
```shell
curl -u 'username:password' 'http://localhost:9000/api/bounces'
```

Or by querying the database directly:
```sql
SELECT bounces.created_at,
    bounces.subscriber_id,
    subscribers.uuid AS subscriber_uuid,
    subscribers.email AS email
FROM bounces
LEFT JOIN subscribers ON (subscribers.id = bounces.subscriber_id)
ORDER BY bounces.created_at DESC LIMIT 1000;
```
