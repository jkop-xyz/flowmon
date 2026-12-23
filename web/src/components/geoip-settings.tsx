import { useQueryClient } from "@tanstack/react-query"
import { AlertTriangle, ExternalLink, RefreshCw } from "lucide-react"
import { useState, type FormEvent, type ReactNode } from "react"

import { CollapsibleRow, RowHelp } from "@/components/collapsible-row"
import { EnvLock, SettingValue } from "@/components/collection-settings"
import { DBIPAttribution } from "@/components/geoip"
import { Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo, WriteGate } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { ResponsiveTable } from "@/components/responsive-table"
import { Status } from "@/components/status"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { TableCell, TableRow } from "@/components/ui/table"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { retryGeoIP, saveGeoIP, type GeoIPDatabase, type GeoIPStatus } from "@/lib/api"
import { formatDateTime } from "@/lib/format"
import { sourceLabels, useGeoIP, usesDBIP } from "@/lib/geoip"
import { geoIPQuery } from "@/lib/queries"
import { useSaveMutation, type Feedback } from "@/lib/query-client"

function useGeoIPMutation<A>(fn: (a: A) => Promise<GeoIPStatus>, feedback: Feedback<A, GeoIPStatus>) {
  const client = useQueryClient()
  return useSaveMutation({ mutationFn: fn, onSuccess: (s) => client.setQueryData(geoIPQuery().queryKey, s) }, feedback)
}

const kindLabels: Record<GeoIPDatabase["kind"], string> = { country: "Countries", asn: "ASN Owners" }

const geoipDocs = "https://github.com/jkop-xyz/flowmon/blob/main/docs/deploy.md#geoip-databases"

/** GeoIP as rows: the databases, whether Flowmon downloads them, and the MaxMind account. */
export function GeoIPRows() {
  const query = useGeoIP()
  const body = (content: (status: GeoIPStatus) => ReactNode) =>
    query.isPending ? (
      <SectionSkeleton rows={2} />
    ) : query.isLoadingError ? (
      <QueryError title="Couldn't load the GeoIP status" error={query.error} />
    ) : (
      <>
        <RefreshError what="the GeoIP status" query={query} />
        {content(query.data)}
      </>
    )
  return (
    <>
      <DatabasesRow status={query.data} failed={query.isError} now={query.dataUpdatedAt}>
        {body((status) => <GeoIPDetails status={status} now={query.dataUpdatedAt} />)}
      </DatabasesRow>
      <DownloadRow status={query.data}>{body}</DownloadRow>
      <CollapsibleRow
        id="maxmind"
        heading="h3"
        title="MaxMind GeoLite2 account"
        summary={
          query.data && (
            <SettingValue locked={query.data.locks.maxMind}>{query.data.maxMindConfigured ? "Set" : "Not set"}</SettingValue>
          )
        }
      >
        {body((status) => (
          <WriteGate permission="settings:write">
            <MaxMindForm key={status.maxMindAccountId ?? ""} status={status} />
          </WriteGate>
        ))}
      </CollapsibleRow>
    </>
  )
}

/** Each database's source and age on the summary, or which aren't loaded. It opens by itself while one isn't. */
function DatabasesRow({ status, failed, now, children }: { status?: GeoIPStatus; failed: boolean; now: number; children: ReactNode }) {
  const missing = status?.databases.filter((d) => !d.source) ?? []
  const sources = [...new Set(status?.databases.map((d) => d.source && sourceLabels[d.source]))]
  const age = status?.databases
    .map((d) => d.updatedAt ?? d.builtAt)
    .filter((iso): iso is string => !!iso)
    .sort()[0]
  return (
    <CollapsibleRow
      id="geoip"
      heading="h3"
      title="Databases"
      summary={
        status &&
        (missing.length > 0 ? (
          <Status tone="warning" label={`${missing.map((d) => kindLabels[d.kind]).join(" and ")} not loaded`} />
        ) : (
          <Status
            tone={status.databases.some((d) => d.error) ? "warning" : "ok"}
            label={sources.join(" and ")}
            detail={age && <TimeAgo iso={age} now={now} />}
          />
        ))
      }
      attention={failed || missing.length > 0}
    >
      {children}
    </CollapsibleRow>
  )
}

/** Download databases on and off, from the closed row too, and Check now. */
function DownloadRow({ status, children: body }: { status?: GeoIPStatus; children: (content: (s: GeoIPStatus) => ReactNode) => ReactNode }) {
  const canWrite = useCan("settings:write")
  const toggle = useGeoIPMutation(saveGeoIP, {
    success: (v) => (v.download ? "Flowmon downloads the databases." : "Flowmon stops downloading the databases."),
    failed: "Couldn't change the download setting",
    show: "geoip-download",
  })
  const retry = useGeoIPMutation(retryGeoIP, { success: "Checking for new databases.", failed: "Couldn't start the check" })
  return (
    <CollapsibleRow
      id="geoip-download"
      heading="h3"
      title="Download databases"
      summary={status && <SettingValue locked={status.locks.download}>{status.downloadsEnabled ? "On" : "Off"}</SettingValue>}
      action={
        canWrite &&
        status && (
          <Switch
            checked={status.downloadsEnabled}
            disabled={status.locks.download || toggle.isPending}
            onCheckedChange={(on: boolean) => toggle.mutate({ download: on })}
            aria-label="Download databases"
          />
        )
      }
      attention={!!toggle.error}
    >
      {body((status) => (
        <>
          <p className="text-sm text-muted-foreground">
            {status.locks.download ? (
              <EnvLock env="FLOWMON_GEOIP_DOWNLOAD" />
            ) : status.downloadsEnabled ? (
              "Flowmon downloads and updates the databases itself each week: MaxMind GeoLite2 with an account, DB-IP Lite without one. Check now retries a failed download at once."
            ) : (
              "Off: only MMDB files you put in the GeoIP folder are used."
            )}
          </p>
          {status.downloadsEnabled && (
            <WriteGate permission="settings:write">
              <div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={status.downloading || retry.isPending}
                  onClick={() => retry.mutate(undefined)}
                >
                  <RefreshCw className={status.downloading ? "animate-spin" : undefined} />
                  {status.downloading ? "Checking…" : "Check now"}
                </Button>
              </div>
            </WriteGate>
          )}
          <FormError error={toggle.error ?? retry.error} />
        </>
      ))}
    </CollapsibleRow>
  )
}

function GeoIPDetails({ status, now }: { status: GeoIPStatus; now: number }) {
  const problems = status.databases.filter((d) => d.error)
  return (
    <>
      <RowHelp href={geoipDocs} external>
        Each Remote IP's country and ASN Owner are looked up when its Flow is stored. They come from MMDB files in{" "}
        <code className="font-mono text-ident">{status.dir}</code>, else from MaxMind GeoLite2 or DB-IP Lite.
      </RowHelp>
      <ResponsiveTable
        label="GeoIP databases"
        rows={status.databases}
        rowKey={(d) => d.kind}
        columns={[
          { id: "data", header: "Data", className: "font-medium", cell: (d) => kindLabels[d.kind], phone: "title" },
          {
            id: "source",
            header: "Source",
            cell: (d) => d.source && <Badge variant="secondary">{sourceLabels[d.source]}</Badge>,
            phone: { slot: "value", cell: (d) => (d.source ? sourceLabels[d.source] : <Badge variant="warning">Not loaded</Badge>) },
          },
          {
            id: "database",
            header: "Database",
            cell: (d) => (
              <span className="font-mono text-ident" title={d.path}>
                {d.type}
              </span>
            ),
            phone: { slot: "detail", cell: (d) => d.source && <span className="font-mono">{d.type}</span> },
          },
          {
            id: "built",
            header: "Built",
            cell: (d) => d.builtAt && <TimeAgo iso={d.builtAt} now={now} />,
            phone: { slot: "detail", cell: (d) => d.source && d.builtAt && <>built <TimeAgo iso={d.builtAt} now={now} /></> },
          },
          {
            id: "updated",
            header: "Updated",
            cell: (d) => d.updatedAt && <TimeAgo iso={d.updatedAt} now={now} />,
            phone: { slot: "detail", cell: (d) => d.source && d.updatedAt && <>updated <TimeAgo iso={d.updatedAt} now={now} /></> },
          },
        ]}
        desktopRow={(d, cells) =>
          d.source ? (
            <TableRow>{cells}</TableRow>
          ) : (
            // A database that isn't loaded has no source, type or dates: one cell says so.
            <TableRow>
              {cells[0]}
              <TableCell colSpan={4}>
                <Badge variant="warning">Not loaded</Badge>
              </TableCell>
            </TableRow>
          )
        }
      />

      {problems.map((d) => (
        <Alert key={d.kind} variant="warning">
          <AlertTriangle />
          <AlertTitle>{kindLabels[d.kind]}: the last update failed</AlertTitle>
          <AlertDescription>
            <p>{d.error}</p>
            {d.lastAttempt && (
              <p>Last tried {formatDateTime(d.lastAttempt)}. Flowmon tries again every few hours, or now with Check now.</p>
            )}
          </AlertDescription>
        </Alert>
      ))}
      {status.warnings.length > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>Some files in {status.dir} were ignored</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {status.warnings.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}
      {usesDBIP(status) && (
        <p className="text-sm text-muted-foreground">
          DB-IP Lite data is licensed under CC BY 4.0: <DBIPAttribution />.
        </p>
      )}
    </>
  )
}

function MaxMindForm({ status }: { status: GeoIPStatus }) {
  const [accountId, setAccountId] = useState(status.maxMindAccountId ?? "")
  const [licenseKey, setLicenseKey] = useState("")
  const confirm = useConfirm()
  const save = useGeoIPMutation(saveGeoIP, { success: "MaxMind account saved.", failed: "Couldn't save the MaxMind account" })
  const locked = status.locks.maxMind
  const stored = status.maxMindAccountId ?? ""
  const changed = accountId.trim() !== stored || licenseKey.trim() !== ""
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(
      { maxMindAccountId: accountId.trim(), maxMindLicenseKey: licenseKey.trim() },
      { onSuccess: () => setLicenseKey("") },
    )
  }
  const remove = async () => {
    const ok = await confirm({
      title: "Remove the MaxMind account?",
      body: <p>Flowmon forgets the account and its license key and uses DB-IP Lite instead. Databases already downloaded stay until replaced. To bring it back you need the account ID and the license key again.</p>,
      confirmLabel: "Remove account",
      destructive: true,
    })
    if (ok) save.mutate({ maxMindAccountId: "" }, { onSuccess: () => setAccountId("") })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <p className="text-sm text-muted-foreground">
        GeoLite2 is a little more detailed than DB-IP Lite, and free with an account.{" "}
        <a
          href="https://www.maxmind.com/en/geolite2/signup"
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 underline underline-offset-4"
        >
          Sign up at MaxMind
          <ExternalLink className="size-3" />
        </a>
        , then create a license key under Manage License Keys. The key is stored encrypted.
      </p>
      {locked ? (
        <EnvLock env="FLOWMON_MAXMIND_ACCOUNT_ID" />
      ) : (
        <>
          <div className="grid gap-4 md:grid-cols-2">
            <Field id="maxmind-account" label="Account ID">
              <Input
                id="maxmind-account"
                inputMode="numeric"
                autoComplete="off"
                placeholder="e.g. 123456"
                value={accountId}
                onChange={(e) => setAccountId(e.target.value)}
              />
            </Field>
            <Field
              id="maxmind-key"
              label="License key"
              hint={status.maxMindConfigured ? "Saved. Leave empty to keep it." : undefined}
            >
              <Input
                id="maxmind-key"
                type="password"
                autoComplete="new-password"
                placeholder={status.maxMindConfigured ? "••••••••••••" : ""}
                value={licenseKey}
                onChange={(e) => setLicenseKey(e.target.value)}
              />
            </Field>
          </div>
          {status.maxMindWarning && <p className="text-sm text-warning-foreground">{status.maxMindWarning}</p>}
          <FormError error={save.error} />
          <FormActions>
            {stored && (
              <Button type="button" size="sm" variant="ghost" onClick={remove} disabled={save.isPending}>
                Remove account
              </Button>
            )}
            <Button type="submit" size="sm" disabled={!changed || save.isPending || accountId.trim() === ""}>
              {stored ? "Save" : "Save and download"}
            </Button>
          </FormActions>
        </>
      )}
    </form>
  )
}
