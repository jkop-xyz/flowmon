import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Check, Copy, KeyRound, Trash2 } from "lucide-react"
import { useState, type FormEvent } from "react"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow } from "@/components/collapsible-row"
import { Field, FormActions, FormError, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { useConfirm } from "@/hooks/use-confirm"
import type { Permission } from "@/lib/auth"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { useSaveMutation } from "@/lib/query-client"
import {
  createToken,
  expiries,
  isExpired,
  permissionLabels,
  permissionSummary,
  presets,
  revokeToken,
  type ApiToken,
  type TokenExpiry,
} from "@/lib/tokens"
import { apiTokensQuery } from "@/lib/queries"

/** Profile → API tokens, as a row: how many there are, and Add token from the closed row. */
export function ApiTokensRow({ permissions }: { permissions: Permission[] }) {
  const queryClient = useQueryClient()
  const query = useQuery(apiTokensQuery())
  const [creating, setCreating] = useState(false)
  const [issued, setIssued] = useState<{ name: string; secret: string } | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: apiTokensQuery().queryKey })
  const confirm = useConfirm()
  const revoke = useSaveMutation({
    mutationFn: (t: ApiToken) => revokeToken(t.id),
    onSuccess: refresh,
  }, { success: (t) => `Revoked "${t.name}".`, failed: "Couldn't revoke the token" })
  const count = query.data?.tokens.length

  return (
    <CollapsibleRow
      id="api-tokens"
      heading="h2"
      title="API tokens"
      hint="A token can do at most what you can, and stops when you are disabled or your role is lowered."
      summary={
        count !== undefined && (
          <span className="text-sm text-muted-foreground">{count === 0 ? "None yet" : count === 1 ? "1 token" : `${count} tokens`}</span>
        )
      }
      action={!creating && <AddButton noun="token" onClick={() => setCreating(true)} />}
      targeted={creating || !!issued}
    >
      <p className="text-sm text-muted-foreground">For scripts, Home Assistant, Grafana and other tools.</p>
      {issued && <IssuedToken {...issued} onDone={() => setIssued(null)} />}
      {creating && (
        <Section sub title="Add token">
          <CreateTokenForm
            own={permissions}
            onDone={(i) => {
              setCreating(false)
              if (i) setIssued(i)
            }}
          />
        </Section>
      )}
      <RefreshError what="your tokens" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load your tokens" error={query.error} />
      ) : (
        <TokenTable
          tokens={query.data.tokens}
          now={query.dataUpdatedAt}
          pending={revoke.isPending}
          onRevoke={async (t) => {
            const ok = await confirm({
              title: `Revoke "${t.name}"?`,
              body: <p>Anything using it stops working at once. A revoked token can't come back: make a new one.</p>,
              confirmLabel: "Revoke token",
              destructive: true,
            })
            if (ok) revoke.mutate(t)
          }}
        />
      )}
      <FormError error={revoke.error} />
    </CollapsibleRow>
  )
}

/** The token just created, shown once. */
function IssuedToken({ name, secret, onDone }: { name: string; secret: string; onDone: () => void }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(secret)
      setCopied(true)
    } catch {
      // No clipboard access (plain HTTP, say): the token is selectable below.
    }
  }
  return (
    <Alert variant="warning">
      <KeyRound />
      <AlertTitle>Token "{name}" created</AlertTitle>
      <AlertDescription>
        <p className="font-medium text-foreground">Copy it now. You won't see it again.</p>
        <div className="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center">
          <code className="min-w-0 flex-1 rounded-md border bg-background px-2 py-1.5 font-mono text-sm break-all text-foreground select-all">
            {secret}
          </code>
          <div className="flex gap-2">
            <Button size="sm" variant="outline" onClick={copy}>
              {copied ? <Check /> : <Copy />}
              {copied ? "Copied" : "Copy"}
            </Button>
            <Button size="sm" onClick={onDone}>
              I've saved it
            </Button>
          </div>
        </div>
      </AlertDescription>
    </Alert>
  )
}

function CreateTokenForm({ own, onDone }: { own: Permission[]; onDone: (issued?: { name: string; secret: string }) => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState("")
  const [expiry, setExpiry] = useState<TokenExpiry>("90d")
  const [picked, setPicked] = useState<Permission[]>(() => own.filter((p) => p === "read"))
  const { errors, check, clear } = useFieldErrors({ name: "token-name" })
  const save = useMutation({
    mutationFn: () => createToken({ name: name.trim(), expiry, permissions: picked }),
    onSuccess: async (r) => {
      await queryClient.invalidateQueries({ queryKey: apiTokensQuery().queryKey })
      onDone({ name: r.token.name, secret: r.secret })
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (check({ name: missing(name, "Name the token, so you know what it is for.") })) save.mutate()
  }
  const toggle = (p: Permission, on: boolean) => setPicked(own.filter((q) => (q === p ? on : picked.includes(q))))

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-[1fr_12rem]">
        <Field id="token-name" label="Name" hint="What it is for, such as Home Assistant." error={errors.name}>
          <Input
            id="token-name"
            value={name}
            onChange={(e) => {
              setName(e.target.value)
              clear("name")
            }}
            maxLength={64}
            autoComplete="off"
            autoFocus
            {...invalid("token-name", errors.name)}
          />
        </Field>
        <Field id="token-expiry" label="Expires">
          <Select value={expiry} onValueChange={(v) => setExpiry(v as TokenExpiry)}>
            <SelectTrigger id="token-expiry" className="w-full">
              <SelectValue>{expiries.find((e) => e.value === expiry)?.label}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {expiries.map((e) => (
                <SelectItem key={e.value} value={e.value}>
                  {e.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      </div>
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-sm font-medium">Permissions</legend>
        <div className="flex flex-wrap gap-2">
          {presets.map((p) => (
            <Button key={p.label} type="button" size="sm" variant="outline" onClick={() => setPicked(p.pick(own))}>
              {p.label}
            </Button>
          ))}
        </div>
        <div className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
          {own.map((p) => (
            <label key={p} className="flex min-h-8 items-center gap-2 text-sm">
              <input
                type="checkbox"
                className="size-4 accent-primary"
                checked={picked.includes(p)}
                onChange={(e) => toggle(p, e.target.checked)}
              />
              {permissionLabels[p] ?? p}
            </label>
          ))}
        </div>
        <p className="text-xs text-muted-foreground">Only what your role allows is offered.</p>
      </fieldset>
      <FormError error={save.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={() => onDone()}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={save.isPending || picked.length === 0}>
          Create token
        </Button>
      </FormActions>
    </form>
  )
}

/** A list of tokens with a revoke button each; the Users page uses it too. */
export function TokenTable({
  tokens,
  now,
  pending,
  onRevoke,
}: {
  tokens: ApiToken[]
  now: number
  pending: boolean
  onRevoke: (t: ApiToken) => void
}) {
  const opens = useOpenRows()
  if (tokens.length === 0) return <p className="text-sm text-muted-foreground">No API tokens.</p>
  return (
    <ResponsiveTable
      label="API tokens"
      rows={tokens}
      rowKey={(t) => String(t.id)}
      columns={[
        {
          id: "name",
          header: "Name",
          className: "font-medium whitespace-nowrap",
          cell: (t) => (
            <>
              {t.name}
              <div className="font-mono text-xs font-normal text-muted-foreground">{t.prefix}…</div>
            </>
          ),
          phone: { slot: "title", cell: (t) => t.name },
        },
        { id: "prefix", header: "Prefix", desktop: false, cell: (t) => <span className="font-mono">{t.prefix}…</span>, phone: "detail" },
        {
          id: "can",
          header: "Can",
          className: "max-w-64 min-w-40 text-xs whitespace-normal text-muted-foreground",
          cell: (t) => permissionSummary(t.permissions),
          phone: { slot: "body", cell: (t) => <span className="text-xs text-muted-foreground">{permissionSummary(t.permissions)}</span> },
        },
        {
          id: "created",
          header: "Created",
          className: "whitespace-nowrap text-muted-foreground",
          cell: (t) => <TimeAgo iso={t.createdAt} now={now} />,
          phone: {
            slot: "detail",
            cell: (t) => (
              <>
                created <TimeAgo iso={t.createdAt} now={now} />
              </>
            ),
          },
        },
        {
          id: "expires",
          header: "Expires",
          className: "whitespace-nowrap text-muted-foreground",
          cell: (t) =>
            t.expiresAt === null ? "Never" : isExpired(t, now) ? <Badge variant="destructive">Expired</Badge> : <TimeAgo iso={t.expiresAt} now={now} />,
          phone: {
            slot: "value",
            cell: (t) =>
              t.expiresAt === null ? (
                "Never expires"
              ) : isExpired(t, now) ? (
                <Badge variant="destructive">Expired</Badge>
              ) : (
                <span>
                  expires <TimeAgo iso={t.expiresAt} now={now} />
                </span>
              ),
          },
        },
        {
          id: "last-used",
          header: "Last used",
          className: "whitespace-nowrap text-muted-foreground",
          cell: (t) =>
            t.lastUsedAt ? (
              <>
                <TimeAgo iso={t.lastUsedAt} now={now} />
                {t.lastUsedIp && <div className="font-mono text-xs">{t.lastUsedIp}</div>}
              </>
            ) : (
              "Never"
            ),
          phone: {
            slot: "detail",
            cell: (t) => <>last used {t.lastUsedAt ? <TimeAgo iso={t.lastUsedAt} now={now} /> : "never"}</>,
          },
        },
        {
          id: "actions",
          header: <span className="sr-only">Actions</span>,
          th: { className: "sticky right-0 w-0 bg-card" },
          className: "sticky right-0 bg-card",
          cell: (t) => (
            <Button size="icon-sm" variant="ghost" aria-label={`Revoke ${t.name}`} title="Revoke" disabled={pending} onClick={() => onRevoke(t)}>
              <Trash2 />
            </Button>
          ),
          phone: "hidden",
        },
      ]}
      open={(t) =>
        opens(
          String(t.id),
          <Button size="sm" variant="outline" disabled={pending} onClick={() => onRevoke(t)}>
            <Trash2 />
            Revoke {t.name}
          </Button>,
        )
      }
    />
  )
}
