import { useQuery } from "@tanstack/react-query"
import { Check, Copy, KeyRound } from "lucide-react"
import { useState } from "react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { fetchSettings, type SourceKind } from "@/lib/api"
import { receiveAddress } from "@/lib/receive-address"

export function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
    } catch {
      // No clipboard access (plain HTTP, say): the text is selectable.
    }
  }
  return (
    <Button type="button" size="sm" variant="outline" onClick={copy}>
      {copied ? <Check /> : <Copy />}
      {copied ? "Copied" : "Copy"}
    </Button>
  )
}

/** The address senders of a kind that receives pushes (OTLP logs, Journal) post to: the Public URL, else the address this page was opened at. */
function useReceiveBase(receivePath?: string, keyInPath?: boolean) {
  const settings = useQuery({ queryKey: ["settings"], queryFn: ({ signal }) => fetchSettings(signal) })
  const publicUrl = settings.data?.publicUrl.value.replace(/\/+$/, "")
  return {
    address: receivePath ? receiveAddress(publicUrl || window.location.origin, receivePath, !!keyInPath) : "",
    openedAt: !!settings.data && !publicUrl,
  }
}

export function ReceiveAddress({ kind }: { kind: SourceKind }) {
  const { address, openedAt } = useReceiveBase(kind.receivePath, kind.keyInPath)
  if (!kind.receivePath) return null
  // A sender that can't send a header has the key in the address; the key is shown only once, so a placeholder stands for it.
  const shown = kind.keyInPath ? `${address}/<key>` : address
  return (
    <div className="flex flex-col gap-1 text-sm">
      <span className="text-muted-foreground">Address to send to</span>
      <div className="flex flex-wrap items-center gap-2">
        <code className="min-w-0 rounded-md border bg-muted px-2 py-1 font-mono text-sm break-all select-all">
          {shown}
        </code>
        <CopyButton text={shown} />
      </div>
      {kind.keyInPath && (
        <span className="text-xs text-muted-foreground">
          Replace <code className="font-mono">&lt;key&gt;</code> with the key Flowmon showed when you added this source.
          Keep the port and leave off a trailing slash: the uploader would otherwise put its own port inside the key.
        </span>
      )}
      {openedAt && (
        <span className="text-xs text-muted-foreground">
          This is the address you opened Flowmon at. Set the Public URL in Settings if senders reach it another way.
        </span>
      )}
    </div>
  )
}

/** A key Flowmon just made, shown once. For a sender that can't send a header the key is part of the address, so that is what is shown. */
export function IssuedKey({
  name,
  secret,
  kind,
  onDone,
}: {
  name: string
  secret: string
  kind?: SourceKind
  onDone: () => void
}) {
  const { address } = useReceiveBase(kind?.receivePath, kind?.keyInPath)
  const inPath = !!kind?.keyInPath && !!address
  const shown = inPath ? `${address}/${secret}` : secret
  return (
    <Alert variant="warning">
      <KeyRound />
      <AlertTitle>{inPath ? `Address for "${name}"` : `Key for "${name}"`}</AlertTitle>
      <AlertDescription>
        <p className="font-medium text-foreground">Copy it now. You won't see it again.</p>
        <div className="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center">
          <code className="min-w-0 flex-1 rounded-md border bg-background px-2 py-1.5 font-mono text-sm break-all text-foreground select-all">
            {shown}
          </code>
          <div className="flex gap-2">
            <CopyButton text={shown} />
            <Button type="button" size="sm" onClick={onDone}>
              Done
            </Button>
          </div>
        </div>
        <p className="mt-2">
          {inPath
            ? "The key is the last part of the address. Put the whole address in journal-upload.conf as URL=, with the port and no trailing slash, and keep it off command lines and out of anything others can read."
            : "Give it to the sender as a Bearer token."}
        </p>
      </AlertDescription>
    </Alert>
  )
}
