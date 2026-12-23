# Single sign-on

Sign in to Flowmon with the identity provider you already run (Authentik, Authelia, Keycloak, Pocket ID, Zitadel, Google, ...). You get one login and your provider's two-factor sign-in. Flowmon speaks OpenID Connect (authorization code flow with PKCE). Password logins stay available next to it.

You need the [Public URL](configuration.md) set (Settings → Public URL, or `FLOWMON_PUBLIC_URL`), because the provider sends people back to it.

## Set it up

1. In your provider, create an OpenID Connect application (a confidential client) with this redirect URL, where `<Public URL>` is your Public URL without a trailing slash:

   ```
   <Public URL>/api/auth/oidc/callback
   ```

   For `https://flowmon.example.net` that is `https://flowmon.example.net/api/auth/oidc/callback`. Settings → Access → Single sign-on shows the exact address.
2. Copy the issuer URL, client ID and client secret into Settings → Access → Single sign-on (admins only), or set them in the environment, which locks the page. Flowmon reads `<issuer>/.well-known/openid-configuration` when you save.
3. Decide who gets in (see below), then open the login page. It shows the button.

Use the issuer exactly as the provider's discovery document names it. Some providers end it with a slash and some don't (Authentik does: `https://auth.example.net/application/o/flowmon/`).

## Settings

| Setting | Environment variable | Default | Meaning |
|---|---|---|---|
| Issuer URL | `FLOWMON_OIDC_ISSUER` | none | The provider's address. Setting it in the environment locks every setting here |
| Client ID | `FLOWMON_OIDC_CLIENT_ID` | none | |
| Client secret | `FLOWMON_OIDC_CLIENT_SECRET` (or `_FILE`) | none | Saved in the page, it is sealed with `secret.key` in the data directory and never shown again; leave the field empty to keep it. If you change the issuer, enter it again |
| Scopes | `FLOWMON_OIDC_SCOPES` | `openid profile email groups` | Space or comma separated. `openid` is always requested |
| Groups claim | `FLOWMON_OIDC_GROUPS_CLAIM` | `groups` | The ID token claim that lists a person's groups: a list of names, or one name |
| Admin group | `FLOWMON_OIDC_ADMIN_GROUP` | none | Members become Admins |
| Operator group | `FLOWMON_OIDC_OPERATOR_GROUP` | none | Members become Operators |
| Viewer group | `FLOWMON_OIDC_VIEWER_GROUP` | none | Members become Viewers |
| Create users on first sign-in | `FLOWMON_OIDC_CREATE_USERS` | `false` | Make an account for a person Flowmon doesn't know yet |
| Button label | `FLOWMON_OIDC_BUTTON_LABEL` | `Sign in with SSO` | Text on the login page |

The page's settings are stored in the App Store, so single sign-on waits while the App Store is down, like every login.

## Who gets in

Flowmon knows a provider account by the pair issuer and `sub` (the subject), never by email address or username. A provider that lets people choose their own email can't take over an account that way.

- **Linked account**: signs in as the Flowmon user it is linked to.
- **Unknown account, "Create users" off** (default): refused with "Ask an admin to add you." Either turn "Create users" on, or let each person link their own account (below).
- **Unknown account, "Create users" on**: Flowmon makes a user without a password. The username comes from `preferred_username`, or else the part of the email before the `@`, made valid and unique (`alice`, then `alice-2`). It never joins an existing user of the same name. Without group settings the new user is a Viewer; an Admin can change that on the Users page.
- **Disabled users** are refused.

### Link an existing user

A user with a password opens Profile → Single sign-on and chooses "Link your SSO account". After they sign in at the provider, that provider account belongs to their Flowmon user, and the Users page shows "Password and SSO". "Unlink" removes it. A user without a password can't unlink, since that would lock them out.

An Admin without a password can set one under Profile → Password, to sign in with when the provider is down. For anyone else without one, an Admin sets a one-time password on the Users page. If no Admin can sign in, run `flowmon admin reset-password <username>` where Flowmon runs.

## Roles from groups

When any of the admin, operator or viewer group is set, Flowmon works out the role at every sign-in from the groups claim, highest first (Admin, then Operator, then Viewer), and stores it. A person in none of the groups is refused. When the role changes, the person's other sessions end, as with a change on the Users page. If the change would demote the last active Admin, the sign-in is refused with a message instead; fix the groups or add another Admin first.

With no group set, the role stored in Flowmon applies, and groups are ignored.

Flowmon reads groups from the ID token. If your provider leaves them out, add them in the provider: a `groups` scope or claim mapping.

## Signing out

Logging out ends the Flowmon session. For a session that began with single sign-on, when the provider's discovery document names an `end_session_endpoint`, the browser then goes there (with `client_id`) to end the provider's session too. Otherwise only the Flowmon session ends.

## Examples

### Authentik

1. Applications → Providers → Create → OAuth2/OpenID Provider. Client type Confidential, redirect URI (strict) `https://flowmon.example.net/api/auth/oidc/callback`, signing key any RSA or ECDSA key.
2. Under Advanced protocol settings, keep the scopes `openid`, `email` and `profile`. Authentik puts a `groups` claim in the ID token with its default `profile` scope mapping, listing the user's group names.
3. Create an Application that uses the provider; bind the groups that may sign in (leave it open to all, or bind groups to restrict it).
4. In Flowmon: issuer `https://auth.example.net/application/o/<application slug>/` (with the trailing slash), the client ID and secret from the provider, admin group `flowmon-admins`, operator group `flowmon-operators`, viewer group `flowmon-viewers`.

Environment form:

```
FLOWMON_PUBLIC_URL=https://flowmon.example.net
FLOWMON_OIDC_ISSUER=https://auth.example.net/application/o/flowmon/
FLOWMON_OIDC_CLIENT_ID=<client id>
FLOWMON_OIDC_CLIENT_SECRET_FILE=/run/secrets/flowmon_oidc_secret
FLOWMON_OIDC_ADMIN_GROUP=flowmon-admins
FLOWMON_OIDC_OPERATOR_GROUP=flowmon-operators
FLOWMON_OIDC_VIEWER_GROUP=flowmon-viewers
FLOWMON_OIDC_BUTTON_LABEL=Sign in with Authentik
```

### Pocket ID

1. OIDC Clients → Add OIDC client. Name `Flowmon`, callback URL `https://flowmon.example.net/api/auth/oidc/callback`. Leave PKCE on. Copy the client ID and secret.
2. Pocket ID's issuer is its own address, `https://id.example.net` (no path, no trailing slash).
3. Restrict the client to the user groups that may sign in. Pocket ID sends the user's groups in the `groups` claim with the `groups` scope, which is in Flowmon's default scopes.
4. In Flowmon: issuer `https://id.example.net`, the client ID and secret, and the group names you created in Pocket ID.

Environment form:

```
FLOWMON_PUBLIC_URL=https://flowmon.example.net
FLOWMON_OIDC_ISSUER=https://id.example.net
FLOWMON_OIDC_CLIENT_ID=<client id>
FLOWMON_OIDC_CLIENT_SECRET_FILE=/run/secrets/flowmon_oidc_secret
FLOWMON_OIDC_ADMIN_GROUP=flowmon-admins
FLOWMON_OIDC_CREATE_USERS=true
FLOWMON_OIDC_BUTTON_LABEL=Sign in with Pocket ID
```

## When it fails

The person sees a short sentence on the login page. Flowmon's log has the details (a rejected token, a failed code exchange, a provider error), so check it first. Common causes: the redirect URL at the provider doesn't match the Public URL exactly, the issuer differs from the provider's discovery document (trailing slash), the clock is off (tokens are checked for expiry), or the groups claim is missing from the ID token.
