# API tokens

A personal API token lets a script, Home Assistant, Grafana or another tool call Flowmon's API without a browser session or your password. Every token belongs to one user, and it can do at most what that user can.

Tokens live in the App Store, so they work only while it is up. `FLOWMON_METRICS_TOKEN` and `FLOWMON_BACKUP_TOKEN` are separate and keep working without it; see [Configuration](configuration.md).

## Create one

1. Open **Profile** from the user menu and find **API tokens**.
2. Choose **Create token**. Give it a name for what uses it, pick an expiry (30 days, 90 days, 1 year or never) and tick the permissions it needs. **Read only** and **Same as my role** fill the boxes for you. Only permissions your role has are offered.
3. Copy the token now. It looks like `fmt_` and 52 letters and digits, and Flowmon shows it once. It keeps only a hash, so a lost token can't be recovered; revoke it and create another.

Treat a token like a password. Anyone who has it can do what it allows until it expires or you revoke it.

## Use one

Send it as a bearer token on any `/api/` route:

```sh
export FLOWMON_API_TOKEN=fmt_...

curl -fsS -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  "http://flowmon.lan:8080/api/overview/network"
```

A write works the same way, if the token holds the permission:

```sh
curl -fsS -X PUT -H "Authorization: Bearer $FLOWMON_API_TOKEN" \
  -H "Content-Type: application/json" -d '{"name":"Kitchen tablet"}' \
  "http://flowmon.lan:8080/api/device-labels/aa:bb:cc:dd:ee:ff"
```

| Answer | Meaning |
|---|---|
| `401` | The token is unknown, revoked or expired, or its owner is disabled. A client address with 10 failed attempts in 15 minutes gets `429` until the oldest ages out. |
| `403` | The token, or its owner's role, lacks the permission the route needs, or the route needs you signed in (see [What a token can do](#what-a-token-can-do)). |
| `503` | The App Store is down, so tokens can't be checked. |

A **backup** token downloads Flow Store backups from `/api/flow-store/backup`, the same as the Settings page does.

### Home Assistant

A REST sensor for the current download rate in bits per second, from a read-only token kept in `secrets.yaml`:

```yaml
sensor:
  - platform: rest
    name: Flowmon WAN download
    resource: http://flowmon.lan:8080/api/overview/network
    headers:
      Authorization: !secret flowmon_bearer   # "Bearer fmt_..."
    value_template: "{{ value_json.wan.now.inBps | float(0) if value_json.wan and value_json.wan.now else 0 }}"
    unit_of_measurement: bit/s
    scan_interval: 60
```

Upload is `value_json.wan.now.outBps`.

## What a token can do

A token holds the permissions you ticked, and a request needs both the token and its owner's current role to allow it. Lower someone's role and their tokens lose that permission on their next request. Disable them and their tokens stop with a `401`. Deleting a user deletes their tokens.

A token can't change how an account signs in, end its sessions, or change where its messages go. Do these signed in; with a token, Flowmon answers `403`:

- Create tokens. A token can still revoke one.
- Change your password or email address.
- Set up or turn off two-factor sign-in, or make new recovery codes.
- Link or unlink single sign-on.
- End your other sessions, or one of them.
- Add or change a personal notification Channel.
- With `users:admin`: reset another user's password or two-factor sign-in, or add or change their personal Channels.

An admin's password reset doesn't end a user's tokens, because a token is a separate credential. Revoke them on the Users page if you want them gone.

## Revoke

Revoke a token on your Profile, and an admin can revoke anyone's from the **API tokens** column on Settings → Users. It stops working at once; there is no cache.

Each token shows when and from which address it was last used. That is written at most once a minute per token.

## API changes

[API changes in 2.8](api-changes-2.8.md) lists the routes, fields and answers that change in 2.8, for scripts written against 2.7.
