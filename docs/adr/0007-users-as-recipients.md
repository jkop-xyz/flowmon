# Users as Recipients keep their delivery addresses in the Flow Store

Status: accepted (2026-12-08).

A Rule or Report can name a user. Users live in the App Store, but sending must work while it is down (ADR 0001, ADR 0006).

## Decision

- The Flow Store table `notification_users` holds a copy of each user's id, username, email address and disabled flag, plus the user's own settings: whether to use email, and the Rules they turned off for themselves. Those settings exist only there. `notify.Users.Sync` refreshes the copy from the App Store after each change a user or admin makes, and every minute; while the App Store is down it fails and the copy stays.
- A Recipient is a Channel id, or `user:<id>`. The engine expands a user into targets from the copy and the Channels: each of their switched-on personal Channels, and their email address through the SMTP Channel an admin chose (`notification_state` key `users:email-channel`).
- Personal Channels are rows of `notification_channels` with an `owner`. Shared lists and routes use owner `""`, so a personal Channel is not found there, not even by an admin; personal routes look up by owner. `ChannelAdded` and `Seed` ignore them, so one never becomes a Recipient of a built-in Rule.
- A delivery's key is `(event, channel, user_id)`. Email to two users goes through the same SMTP Channel, and a user with nowhere to be reached gets a suppressed delivery with an empty Channel, so the Activity log says why. The address is read from the copy when the message is sent, not when it is queued, and every send re-checks that the user still exists, is enabled and still wants the Rule. Disabling a user therefore stops what was already queued.
- A personal Channel can't be an SMTP Channel: users never enter SMTP credentials.

## Consequences

- A user created through single sign-on appears in the copy within a minute, not at once.
- Anyone with `preferences:write` can add a personal webhook, so any signed-in user can make Flowmon send an HTTP request to an address of their choosing. Errors from a personal Channel keep only the far end's status, never its answer, so this can't be used to read pages from addresses the user can't reach themselves. What remains, learning whether an address answers, is accepted on a home network; a deployment that doesn't trust its users should restrict the role.
- The user list on the Rules tab (usernames only) is readable by every signed-in user, as the Rules naming them already are.
