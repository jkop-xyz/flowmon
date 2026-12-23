import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { CollapsibleRow } from "@/components/collapsible-row"
import { EnvLock, SettingValue } from "@/components/collection-settings"
import { ChoiceHint, ChoiceTitle, Field, FormActions, FormError, QueryError, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { choiceNaming } from "@/lib/choice"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { saveSSOSettings, type SSOSettings } from "@/lib/sso"
import { useSaveMutation } from "@/lib/query-client"
import { roots, ssoSettingsQuery } from "@/lib/queries"

/** The provider's host name, as the row's summary shows it. */
function hostOf(issuer: string) {
  try {
    return new URL(issuer).host
  } catch {
    return issuer
  }
}

/** Settings, Access, Single sign-on as a row: the OpenID Connect provider people can sign in with. */
export function SSOSettingsRow() {
  const query = useQuery(ssoSettingsQuery())
  return (
    <CollapsibleRow
      id="sso"
      heading="h3"
      title="Single sign-on"
      summary={
        query.data && (
          <SettingValue locked={query.data.locked}>{query.data.issuer ? hostOf(query.data.issuer) : "Not set up"}</SettingValue>
        )
      }
      hint="Authentik, Authelia, Keycloak, Pocket ID, Zitadel, Google and the like, with their two-factor sign-in. Passwords keep working next to it."
    >
      <p className="text-sm text-muted-foreground">Let people sign in with the identity provider you already run.</p>
      <RefreshError what="the single sign-on settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={4} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the single sign-on settings" error={query.error} />
      ) : (
        <SSOForm settings={query.data} />
      )}
    </CollapsibleRow>
  )
}

function SSOForm({ settings }: { settings: SSOSettings }) {
  const queryClient = useQueryClient()
  const [form, setForm] = useState({
    issuer: settings.issuer,
    clientId: settings.clientId,
    clientSecret: "",
    scopes: settings.scopes.join(" "),
    groupsClaim: settings.groupsClaim,
    adminGroup: settings.adminGroup,
    operatorGroup: settings.operatorGroup,
    viewerGroup: settings.viewerGroup,
    createUsers: settings.createUsers,
    buttonLabel: settings.buttonLabel,
  })
  const save = useSaveMutation({
    mutationFn: () => saveSSOSettings({ ...form, scopes: form.scopes.split(/[\s,]+/).filter(Boolean) }),
    onSuccess: (next) => {
      queryClient.setQueryData(ssoSettingsQuery().queryKey, next)
      queryClient.invalidateQueries({ queryKey: roots.signInMethods })
      queryClient.invalidateQueries({ queryKey: roots.mySSO })
      setForm((f) => ({ ...f, clientSecret: "" }))
    },
  }, { success: "Single sign-on settings saved.", failed: "Couldn't save the single sign-on settings" })
  const set = <K extends keyof typeof form>(key: K, value: (typeof form)[K]) => {
    save.reset()
    setForm((f) => ({ ...f, [key]: value }))
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  const locked = settings.locked
  // The stored secret goes only to the provider it was entered for.
  const issuerMoved = settings.clientSecretSet && form.issuer.trim() !== "" && form.issuer.trim() !== settings.issuer
  const text = (id: string, label: string, key: keyof typeof form, props: { hint?: string; placeholder?: string; mono?: boolean } = {}) => (
    <Field id={id} label={label} hint={props.hint}>
      <Input
        id={id}
        className={props.mono ? "font-mono" : undefined}
        placeholder={props.placeholder}
        disabled={locked}
        value={String(form[key])}
        onChange={(e) => set(key, e.target.value as never)}
      />
    </Field>
  )

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      {locked && <EnvLock env={settings.env} />}
      <Field
        label="Redirect URL"
        hint="Register this address at your provider. It is built from the Public URL, so set that first."
      >
        <code className="rounded-md border bg-muted/40 px-2.5 py-1.5 font-mono text-sm break-all">
          {settings.redirectUrl || "Set the Public URL first (Settings → Public URL)"}
        </code>
      </Field>
      {text("sso-issuer", "Issuer URL", "issuer", {
        mono: true,
        placeholder: "https://auth.example.net/application/o/flowmon/",
        hint: "Exactly as the provider's discovery document names it, trailing slash included. Empty turns single sign-on off.",
      })}
      <div className="grid gap-4 sm:grid-cols-2">
        {text("sso-client-id", "Client ID", "clientId", { mono: true })}
        <Field
          id="sso-client-secret"
          label="Client secret"
          hint={
            issuerMoved
              ? "The issuer changed, so enter the client secret again."
              : settings.clientSecretSet
                ? "Saved and sealed. Leave empty to keep it."
                : undefined
          }
        >
          <Input
            id="sso-client-secret"
            type="password"
            autoComplete="off"
            className="font-mono"
            disabled={locked}
            placeholder={settings.clientSecretSet && !issuerMoved ? "••••••••" : ""}
            value={form.clientSecret}
            onChange={(e) => set("clientSecret", e.target.value)}
          />
        </Field>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        {text("sso-scopes", "Scopes", "scopes", { mono: true, hint: "Separated by spaces. openid is always asked for." })}
        {text("sso-groups-claim", "Groups claim", "groupsClaim", {
          mono: true,
          hint: "The ID token claim that lists a person's groups.",
        })}
      </div>
      <div className="grid gap-4 sm:grid-cols-3">
        {text("sso-admin-group", "Admin group", "adminGroup")}
        {text("sso-operator-group", "Operator group", "operatorGroup")}
        {text("sso-viewer-group", "Viewer group", "viewerGroup")}
      </div>
      <p className="-mt-2 text-xs text-muted-foreground">
        With any group set, the role is worked out from the groups at every sign-in (Admin, then Operator, then Viewer)
        and a person in none of them is refused. With none set, the role stored in Flowmon applies.
      </p>
      <label htmlFor="sso-create-users" className="flex items-center gap-3 text-sm">
        <Switch
          id="sso-create-users"
          checked={form.createUsers}
          disabled={locked}
          onCheckedChange={(v) => set("createUsers", v)}
          {...choiceNaming("sso-create-users")}
        />
        <span>
          <ChoiceTitle id="sso-create-users">Create users on first sign-in</ChoiceTitle>
          <ChoiceHint id="sso-create-users">
            Off, someone the provider knows but Flowmon doesn't is told to ask an admin, or links their own account from
            their profile.
          </ChoiceHint>
        </span>
      </label>
      {text("sso-button-label", "Button label", "buttonLabel", { placeholder: "Sign in with SSO" })}
      <FormError error={save.error} />
      {!locked && (
        <FormActions>
          <Button type="submit" size="sm" disabled={save.isPending}>
            {save.isSuccess ? "Saved" : "Save"}
          </Button>
        </FormActions>
      )}
    </form>
  )
}
