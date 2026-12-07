# Notifications

Reference for Notification Channels. Set them up under Notifications → Channels; each has a **Send test** button.

A Channel's settings are stored in the Flow Store, and its secrets are sealed with `secret.key` in the data directory. If that key changes, its Channels turn off until you enter their secrets again. The API never returns a secret, only which ones are set.

Every request has the header `User-Agent: flowmon/<version>` and a 10 second timeout. A failing far end shows in Flowmon as its status and the start of its answer, such as `ntfy: 401 Unauthorized: {"code":40101,"http":401,"error":"unauthorized"}`.

## Links and the Public URL

A message links to the Flowmon page it is about, built from the Public URL (Settings → Public URL, or `FLOWMON_PUBLIC_URL`, which locks it). It is an absolute `http` or `https` address without a query, such as `https://flowmon.example.net`. Empty, messages are sent without links.

## ntfy

| Setting | Meaning |
|---|---|
| Server | Your ntfy server, default `https://ntfy.sh` |
| Topic | 1 to 64 letters, digits, `-` or `_` |
| Access token | Secret. Sent as `Authorization: Bearer <token>` |
| Username, Password | Secret password. Sent as HTTP Basic. Use a token or a login, not both |

Flowmon publishes as JSON with `POST <server>`. The priority maps to ntfy's: low 2, normal 3, high 4, urgent 5. The link is the notification's `click` action, the tags are ntfy tags, and the body is formatted as Markdown.

## Email

| Setting | Meaning |
|---|---|
| SMTP server, Port | Where to send. Usually 587 with STARTTLS, 465 with TLS, 25 with None |
| Security | STARTTLS, TLS, or None. None sends everything in the clear and is accepted only for a server on a private, loopback or link-local address |
| Username, Password | Secret password. Both or neither. PLAIN, or LOGIN for a server that only offers it |
| From address, From name | The sender |
| To | One or more addresses, one per line or separated by commas |
| Server certificate | Checked by default. "Skip the certificate check" accepts any certificate, for a server on your own network with a self-signed one |

Each message is `multipart/alternative`: the Markdown as plain text, and a small HTML card with inline styles and no remote images. It carries `Message-ID` and `Date`. Messages about the same Rule and subject carry the same `In-Reply-To` and `References`, so mail apps keep them in one conversation. A refusal shows as the server said it, such as `email: 535 5.7.8 Authentication failed`.

## Discord

| Setting | Meaning |
|---|---|
| Webhook URL | Secret, because it holds a token. Channel settings, Integrations, Webhooks |

Flowmon sends one embed: the title (cut at 256 characters), the body as the description (cut at 4096), a colour by priority, the link as the embed's address, and the footer "Flowmon". Messages never ping `@everyone` or roles. When Discord answers 429 with a wait, Flowmon waits that long (at most 30 seconds) and tries once more.

## Telegram

| Setting | Meaning |
|---|---|
| Bot token | Secret. From @BotFather |
| Chat ID | Your own, a group's, or `@channelname`. Send your bot a message and read `chat.id` from `https://api.telegram.org/bot<token>/getUpdates` |

Flowmon sends with `parse_mode: HTML` and converts the Markdown to Telegram's HTML subset, escaping everything else. The link is an "Open in Flowmon" button. A low priority message is sent silently. A 429 is retried once after the wait Telegram gives, at most 30 seconds.

## Gotify

| Setting | Meaning |
|---|---|
| Server | Your Gotify server |
| App token | Secret. Sent as `X-Gotify-Key` |

The priority maps to Gotify's: low 2, normal 5, high 8, urgent 10. The body is displayed as Markdown (`client::display`) and the link opens when the notification is tapped (`client::notification`).

## Webhook

| Setting | Meaning |
|---|---|
| URL | Where to `POST`. `http` or `https` |
| Extra headers | Secret. One `Name: value` per line, such as `Authorization: Bearer abc` |
| Signing secret | Secret. Signs each request, see below |

Any `2xx` answer counts as delivered. Anything else is an error, and the message is not retried by a test.

### Body

`Content-Type: application/json`, UTF-8:

```json
{
  "version": 1,
  "title": "Test from Flowmon",
  "body": "If you can read this, this channel works.",
  "priority": "normal",
  "link": "https://flowmon.example.net/notifications",
  "tags": [],
  "event": null
}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | number | The body's version, `1`. It changes only for a breaking change |
| `title` | string | The message's title |
| `body` | string | The message, in Markdown |
| `priority` | string | `low`, `normal`, `high` or `urgent` |
| `link` | string | Absolute URL of the Flowmon page the message is about; `""` without a Public URL |
| `tags` | array of strings | Short labels, `[]` for none |
| `event` | object or `null` | The Event behind the message, as structured data; `null` for a test |

New fields may be added within version 1, so ignore ones you don't know.

### Signature

With a signing secret, each request carries

```
X-Flowmon-Signature: sha256=<hex>
```

where `<hex>` is the lowercase hex HMAC-SHA256 of the raw request body, keyed with the signing secret. Compute it over the bytes you received, before parsing the JSON, and compare in constant time. For example, in Python:

```python
import hashlib, hmac

def valid(secret: bytes, body: bytes, header: str) -> bool:
    expected = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header)
```
