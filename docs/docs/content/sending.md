# Sending groups

Every message goes out through a *channel*: an SMTP server (Settings -> SMTP) or a [messenger](messengers.md) (Settings -> Messengers). A *sending group* (Settings -> Sending groups) is a named set of channels. Each message sent through a group goes out through one of its channels.

## Where messages go

Settings -> Sending groups has three choices. Each can be a group, or a single SMTP server or messenger.

| Setting                          | Messages                                                                                     |
|:---------------------------------|:---------------------------------------------------------------------------------------------|
| System emails go through         | Opt-in confirmations, password resets, data exports and admin notifications.                 |
| Transactional emails go through  | Messages sent with the [transactional API](apis/transactional.md) that do not name a messenger. |
| Preselected for new campaigns    | The group or channel that new campaigns start with. Each campaign can choose another.          |

Campaigns and transactional messages choose a group or channel by its name (the `messenger` field of the campaign and transactional APIs). Names are unique among SMTP servers, messengers and groups: lowercase letters, digits and dashes.

Settings that would leave any of the three choices with no enabled channel are refused. If the saved settings already leave system emails with no enabled channel (after editing the database by hand, for instance), every admin page shows a banner and the log says so. Until that is fixed, every save is refused unless it fixes it too.

A messenger chosen for system or transactional emails must send them as emails.

## How a group picks a channel

For each message, a group:

1. keeps the enabled channels whose *From addresses/domains* list the message's From address. If none lists it, it keeps every enabled channel;
2. leaves out the channels at their sending limits;
3. picks the one with the lowest *Priority*. Channels with the same priority take turns.

A channel that fails to send a message is used last for a minute, and the message goes to the next channel. The message counts as an error only when every channel fails. A channel can be in many groups, and its limits count across all of them.

## Sending limits

Each SMTP server and messenger can have, in its *Sending* section:

- **Priority**: lower numbers are used first. Channels saved without one have priority 0.
- **Sending limits**: up to ten limits like `10 per 1s`, `100 per 24h` or `3000 per 30d` (s, m, h or d, up to 366 days). Each limit counts the messages in the last period of that length, to the millisecond, so no period of that length ever has more.
- **Reserve for non-campaign emails**: how many messages of each limit of a minute or longer campaigns leave for system and transactional emails. Campaigns stop at the limit minus this.

When every channel of a group is at its limits, a campaign waits, shows when it expects to go on, and continues by itself. While it waits, other running campaigns wait too. System and transactional emails that find every channel at its limits fail.

Counts of a minute or longer are written to the database every second and survive restarts. Shorter ones are kept in memory only. Limits count per channel entry, not per provider account: two entries with the same account each get the whole limit. A message counts once, whatever its number of recipients. A messenger's limits count the messages handed to its server, not those it delivers. Test messages sent from the SMTP settings page are not counted.

`GET /api/settings/sending/usage` returns how much of each limit every channel has used.

Saved settings apply once listmonk restarts. A message whose send fails after the server accepted it may be sent again through another channel.

## API changes

- In `GET /api/config`, `messengers` is a list of `{"name": "...", "type": "group" | "smtp" | "messenger"}`: the groups and enabled channels that campaigns and transactional messages can choose.
- There is no `email` messenger. A campaign or transactional message that names no messenger goes through the group or channel of its setting above.
- The global message rate and sliding window (Settings -> Performance) are gone: use the sending limits of each channel.
