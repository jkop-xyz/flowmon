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
