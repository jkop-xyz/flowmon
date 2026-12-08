import { useQuery } from "@tanstack/react-query"
import { Check, Copy, KeyRound } from "lucide-react"
import { useState } from "react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { fetchSettings, type SourceKind } from "@/lib/api"

function CopyButton({ text }: { text: string }) {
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

/** Where senders of a kind that receives pushes (such as OTLP logs) post to: the Public URL, else the address this page was opened at. */
export function ReceiveAddress({ kind }: { kind: SourceKind }) {
  const settings = useQuery({ queryKey: ["settings"], queryFn: ({ signal }) => fetchSettings(signal) })
  if (!kind.receivePath) return null
  const publicUrl = settings.data?.publicUrl.value.replace(/\/+$/, "")
  const address = `${publicUrl || window.location.origin}${kind.receivePath}`
  return (
    <div className="flex flex-col gap-1 text-sm">
      <span className="text-muted-foreground">Address to send to</span>
      <div className="flex flex-wrap items-center gap-2">
        <code className="min-w-0 rounded-md border bg-muted px-2 py-1 font-mono text-sm break-all select-all">
          {address}
        </code>
        <CopyButton text={address} />
      </div>
      {settings.data && !publicUrl && (
        <span className="text-xs text-muted-foreground">
          This is the address you opened Flowmon at. Set the Public URL in Settings if senders reach it another way.
        </span>
      )}
    </div>
  )
}

/** A key Flowmon just made, shown once. */
export function IssuedKey({ name, secret, onDone }: { name: string; secret: string; onDone: () => void }) {
  return (
    <Alert variant="warning">
      <KeyRound />
      <AlertTitle>Key for "{name}"</AlertTitle>
      <AlertDescription>
        <p className="font-medium text-foreground">Copy it now. You won't see it again.</p>
        <div className="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center">
          <code className="min-w-0 flex-1 rounded-md border bg-background px-2 py-1.5 font-mono text-sm break-all text-foreground select-all">
            {secret}
          </code>
          <div className="flex gap-2">
            <CopyButton text={secret} />
            <Button type="button" size="sm" onClick={onDone}>
              Done
            </Button>
          </div>
        </div>
        <p className="mt-2">Give it to the sender as a Bearer token.</p>
      </AlertDescription>
    </Alert>
  )
}
