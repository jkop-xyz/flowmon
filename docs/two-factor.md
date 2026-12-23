# Two-factor sign-in

Protect password logins with a code from an authenticator app (Google Authenticator, Aegis, 1Password and any other that supports time-based codes). Flowmon uses TOTP as RFC 6238 describes it: SHA-1, 6 digits, 30 seconds. It accepts the code of the current step and one step either side, for clock drift, and refuses a code that was already used.

## Turn it on

Open **Profile → Two-factor sign-in → Set up**. Scan the QR code, or add the secret by typing it, then enter the code the app shows. Flowmon then shows 10 recovery codes once. Each signs you in once if you lose your phone; keep them somewhere other than the phone. The Profile shows how many are left, and **New recovery codes** replaces them all.

The secret is sealed with Flowmon's key (`secret.key` in the data directory), like notification channel secrets. Recovery codes are stored only as hashes.

Nothing changes for the account until the first code is confirmed, so a half-finished setup locks nobody out.

## Signing in

A correct password starts a pending sign-in that lasts 5 minutes. The session starts only after a right code or recovery code. Wrong codes are limited: five end the pending sign-in, and five within 15 minutes block further codes for that user, even right ones, until the window passes. Every wrong code also counts against the client address.

## Requiring it

Admins choose who must use it under **Settings → Users**: nobody (the default), Admins, or everyone with a password. Someone it covers who hasn't set it up is sent to do so right after their password, and can't turn it off afterwards.

## What it doesn't cover

- **Single sign-on.** The identity provider handles its own second factor, so Flowmon doesn't ask again. Accounts with no password are never required to set it up.
- **API tokens.** Tokens are unaffected, and can't set up, change or turn off two-factor sign-in.

## Lost phone and recovery codes

An Admin can reset a user on **Settings → Users** (the shield icon). That turns off their two-factor sign-in, removes their recovery codes and ends their sessions. The user then signs in with their password and can set it up again.

If it is the last Admin who is locked out, run this where Flowmon runs:

```
docker exec -it flowmon flowmon admin reset-2fa admin
```

It does the same (a browser that is signed in notices within a few seconds), doesn't touch the password, and leaves an entry in the audit log. `FLOWMON_ADMIN_USERNAME` and `FLOWMON_ADMIN_PASSWORD` only create the first account when none exists, so they are not a way back in.

## Audit log

The audit log records turning it on and off, new recovery codes, a sign-in that needed a second factor, each wrong code, each recovery code used (with how many are left), and an admin's reset.
