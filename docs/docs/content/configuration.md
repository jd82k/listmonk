# Configuration

### TOML Configuration file
One or more TOML files can be read by passing `--config config.toml` multiple times. Apart from a few low level configuration variables and the database configuration, all other settings can be managed from the `Settings` dashboard on the admin UI.

To generate a new sample configuration file, run `listmonk --new-config`

### Environment variables
Variables defined in config.toml can also be provided as environment variables prefixed by `LISTMONK_` with periods replaced by `__` (double underscore). To start listmonk purely with environment variables without a configuration file, set the environment variables and pass the config flag as `--config=""`.

Supported variables:

| **Environment variable**       | Example value  |
| ------------------------------ | -------------- |
| `LISTMONK_app__address`        | "0.0.0.0:9000" |
| `LISTMONK_db__host`            | db             |
| `LISTMONK_db__port`            | 5432           |
| `LISTMONK_db__user`            | listmonk       |
| `LISTMONK_db__password`        | listmonk       |
| `LISTMONK_db__database`        | listmonk       |
| `LISTMONK_db__ssl_mode`        | disable        |
| `LISTMONK_db__max_open`        | 25             |
| `LISTMONK_db__max_idle`        | 25             |
| `LISTMONK_db__max_lifetime`    | 300s           |
| `LISTMONK_db__params`          | "application_name=listmonk" |


### Lists webhook
To let another service know when lists change, set `webhooks.lists_url` (`LISTMONK_webhooks__lists_url`) and, to sign the notifications, `webhooks.lists_secret` (`LISTMONK_webhooks__lists_secret`). Whenever lists are created, updated or deleted (one notification for a bulk delete), listmonk posts:

```json
{"id": "4f0b…", "event": "list.deleted", "list_ids": [3, 4], "occurred_at": "2026-12-06T10:00:00Z"}
```

`event` is `list.created`, `list.updated` or `list.deleted`. The notification only names the lists: read them through the [lists API](apis/lists.md). With a secret, the `X-Listmonk-Signature` header is `sha256=` followed by the hex HMAC-SHA256 of the body. Notifications are sent in the background, without following redirects; a failed one is retried after 5 seconds, 30 seconds and 2 minutes, with the same `id`, then logged. They may arrive late, twice or out of order, and those still waiting for a retry are lost when listmonk restarts (as it does when settings are saved), so the receiver should read the current lists rather than rely on the order, and check them now and then. Keep tokens out of the URL: use the secret.


### Customizing system templates
See [system templates](templating.md#system-templates).


### HTTP routes
When configuring auth proxies and web application firewalls, use this table.

#### Private admin endpoints.

| Methods | Route              | Description             |
| ------- | ------------------ | ----------------------- |
| `*`     | `/api/*`           | Admin APIs              |
| `GET`   | `/admin/*`         | Admin UI and HTML pages |
| `POST`  | `/webhooks/bounce` | Admin bounce webhook    |


#### Public endpoints to expose to the internet.

| Methods     | Route                        | Description                                   |
| ----------- | ---------------------------- | --------------------------------------------- |
| `GET, POST` | `/subscription/*`            | HTML subscription pages                       |
| `GET`       | `/link/*`                    | Tracked link redirection                      |
| `GET`       | `/campaign/*`                | Pixel tracking image                          |
| `GET`       | `/public/*`                  | Static files for HTML subscription pages      |
| `POST`      | `/webhooks/service/*`        | Bounce webhook endpoints for SES, Azure ACS, Sendgrid, and other supported providers |
| `GET`       | `/uploads/*`                 | The file upload path configured in media settings |
| `GET`       | `/api/public/captcha/altcha` | (if using altcha captcha) The api endpoint for altcha |


### Signed subscriber links

With `security.signed_links.enabled` enabled, unsubscribe, preference, opt-in,
privacy export/deletion, and hosted message URLs require a signature. listmonk generates these links automatically. The signature
covers the URL path and the `exp`, `l` (opt-in list IDs), `manage`, and `auth` query parameters.
Unrelated query parameters, such as UTM tracking tags, can be added, changed, or removed.
Public signup forms and
tracking links/pixels do not require signatures.

**Defaults:** enabled on fresh installs, disabled when upgrading to v7 so existing
links continue to work. Change this in Settings → Security. With signing disabled,
links are generated and accepted without signatures. Enabling it rejects unsigned
links in previously delivered messages; send fresh messages or opt-in confirmations
to provide signed links. Upgrades preserve an existing choice.
Custom public templates must preserve signed URLs: use `.Data.ManageURL`,
`.Data.ExportURL`, and `.Data.WipeURL` in the subscription template, and retain the
current URL (including its query) when submitting subscription and opt-in forms.
Custom opt-in notification templates should use `.ManageURL` instead of appending
`?manage=true` to `.UnsubURL`. Management-link request forms must POST
`action=request-manage` to `.Data.ManageURL`.

A random secret key is created during installation or upgrade in the database setting
`internal.secret_key`. Preserve this setting in backups and across instances;
changing or deleting it invalidates all previously signed links. It is not exposed
through the settings API. A signed subscription link permits campaign unsubscribe
and requesting a management link by email. Preference changes, global blocklisting,
export, and deletion require the separately emailed management link, which expires in an hour.

The `security.signed_links` setting defaults to:
```json
{"enabled": true, "ttl": "120d"}
```
The TTL supports Go duration units and `d` for 24-hour days: `120d` is 120 days; use `0` for no expiry.
Positive durations must be at least one second. Expiry applies to unsubscribe
links too. Each email's links share a signed expiry time, which is preserved when
opening preference pages or hosted messages. Changing the TTL affects new emails
only. With signing enabled, links without a signed expiry are rejected.

#### Secret key
listmonk generates and stores a secret key in the settings table (`internal.secret_key`) when it's first set up. This secret is used to sign links.

To rotate the key, run the following SQL and restart listmonk. This invalidates all previously sent signed links.
```sql
UPDATE settings SET value = TO_JSONB(ENCODE(GEN_RANDOM_BYTES(32), 'hex')) WHERE key = 'internal.secret_key';
```



## Media uploads

#### Using filesystem

When configuring `docker` volume mounts for using filesystem media uploads, you can follow either of two approaches. [The second option may be necessary if](https://github.com/knadh/listmonk/issues/1169#issuecomment-1674475945) your setup requires you to use `sudo` for docker commands. 

After making any changes you will need to run `sudo docker compose stop ; sudo docker compose up`. 

And under `https://listmonk.mysite.com/admin/settings` you put `/listmonk/uploads`. 

#### Using volumes

Using `docker volumes`, you can specify the name of volume and destination for the files to be uploaded inside the container.


```yml
app:
    volumes:
      - type: volume
        source: listmonk-uploads
        target: /listmonk/uploads

volumes:
  listmonk-uploads:
```

!!! note

    This volume is managed by `docker` itself, and you can find the host path with `docker volume inspect listmonk_listmonk-uploads`.

#### Using bind mounts

```yml
  app:
    volumes:
      - ./path/on/your/host/:/path/inside/container
```
Eg:
```yml
  app:
    volumes:
      - ./data/uploads:/listmonk/uploads
```
The files will be available inside `/data/uploads` directory on the host machine.

To use the default `uploads` folder:
```yml
  app:
    volumes:
      - ./uploads:/listmonk/uploads
```

## Logs

### Docker

https://docs.docker.com/engine/reference/commandline/logs/
```
sudo docker logs -f
sudo docker logs listmonk_app -t
sudo docker logs listmonk_db -t
sudo docker logs --help
```
Container info: `sudo docker inspect listmonk_listmonk`

Docker logs to `/dev/stdout` and `/dev/stderr`. The logs are collected by the docker daemon and stored in your node's host path (by default). The same can be configured (/etc/docker/daemon.json) in your docker daemon settings to setup other logging drivers, logrotate policy and more, which you can read about [here](https://docs.docker.com/config/containers/logging/configure/).

### Binary

listmonk logs to `stdout`, which is usually not saved to any file. To save listmonk logs to a file use `./listmonk > listmonk.log`.

Settings -> Logs in admin shows the last 5000 lines of the standard log output but gets erased when listmonk is restarted.

For the [service file](https://github.com/knadh/listmonk/blob/master/listmonk%40.service), you can use `ExecStart=/bin/bash -ce "exec /usr/bin/listmonk --config /etc/listmonk/config.toml --static-dir /etc/listmonk/static >>/etc/listmonk/listmonk.log 2>&1"` to create a log file that persists after restarts. [More info](https://github.com/knadh/listmonk/issues/1462#issuecomment-1868501606).


## Time zone

To change listmonk's time zone (logs, etc.) edit `docker-compose.yml`:
```
environment:
    - TZ=Etc/UTC
```
with any Timezone listed [here](https://en.wikipedia.org/wiki/List_of_tz_database_time_zones). Then run `sudo docker-compose stop ; sudo docker-compose up` after making changes.

## SMTP

### Retries
The `Settings -> SMTP -> Retries` denotes the number of times a message that fails at the moment of sending is retried silently using different connections from the SMTP pool. The messages that fail even after retries are the ones that are logged as errors and ignored.

### Sending limits, priority and use
Each SMTP server in `Settings -> SMTP -> Sending` can have:

- **Use for**: which messages it sends from the default `email` messenger. *Campaigns* (including their test messages), *System emails* (opt-in confirmations, login codes, notifications and transactional messages sent without a messenger), or both. When no server is used for a kind of message, all of them send it. A server chosen by its name (`email-...`) sends anything.
- **Priority**: lower numbers are used first; servers with the same number take turns. A server that fails to send a message is used last for a minute and the message is tried on the next server. The message counts as an error only when every server fails.
- **Sending limits**: up to ten limits like `10 per 1s`, `100 per 24h` or `3000 per 30d`. Each counts the messages in the last period of that length. A server at any of its limits is skipped. When every server for a campaign is at its limits, the campaign waits, shows when it expects to go on, and continues by itself. A system email that finds every server at its limits fails. A campaign message takes its place in the limits of a minute or longer when it is queued, and in the shorter ones when it is sent. If its server is at a shorter limit then and another server can send it, the other server sends it. In the first five seconds a campaign message waits, it gives way to system emails waiting for room in the same server's limits shorter than a minute. Counts are written to the database every second and survive restarts; limits shorter than a minute count in memory only. A limit of `N per 1s` counts each clock second, so up to 2N messages may go out within one second across two of them: keep the campaign message rate below it.
- **Reserve for system emails**: on a server used for both, how many messages of each limit of a minute or longer campaigns leave for system emails.

Limits count per server entry, not per provider account: two entries with the same account each get the whole limit, and an entry deleted and added again starts from zero. A message counts once, whatever its number of recipients. Test messages sent from the SMTP settings page are not counted.

While a campaign waits for limits, other running campaigns wait too, as with the global sliding window, and saved settings apply only once listmonk is restarted. Any error from a server, including one for a single message (such as a rejected address), moves the message to the next server. A message whose send fails after the server accepted it may be sent again through another server.

## SMTP ports
Some server hosts block outgoing SMTP ports (25, 465). You may have to contact your host to unblock them before being able to send e-mails. Eg: [Hetzner](https://docs.hetzner.com/cloud/servers/faq/#why-can-i-not-send-any-mails-from-my-server).

## HELO hostname
By default, listmonk will auto-generate a hostname and advertise that to the SMTP server. Certain hosts such as Google Workspace SMTP and relay require it to be set to a valid hostname (FQDN).


## Performance

### Batch size

The batch size parameter is useful when working with very large lists with millions of subscribers for maximising throughput. It is the number of subscribers that are fetched from the database sequentially in a single cycle (~5 seconds) when a campaign is running. Increasing the batch size uses more memory, but reduces the round trip to the database.
