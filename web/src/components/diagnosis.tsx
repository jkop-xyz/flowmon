import { ChevronRight, CircleCheck } from "lucide-react"
import type { ReactNode } from "react"

import { Link } from "@/components/link"
import { Status } from "@/components/status"
import { Button } from "@/components/ui/button"
import { useConfirm } from "@/hooks/use-confirm"
import type { Diagnosis as DiagnosisData, TestAnswer } from "@/lib/api"
import { describe, fixLabels, isKnown, type DiagnosisFixes } from "@/lib/diagnosis"
import { sourcesLink } from "@/lib/sources"
import { statusWords } from "@/lib/status"
import { cn } from "@/lib/utils"

/**
 * A failure written as a diagnosis: a headline, one sentence of cause, a button for the likely
 * fix where the page can act, and the raw error behind "Technical details". The one way an error
 * from a Data Source, a Channel or a storage test is shown.
 *
 * `cause` and `headline` replace the words when the producer wrote its own, as the storage test does.
 * "Technical details" is left out when the raw error is the text already shown.
 * `compact` is the headline alone, for a line in a list; the full diagnosis is a link away.
 */
export function Diagnosis({
  diagnosis: d,
  fixes = {},
  cause,
  headline,
  compact,
  className,
}: {
  diagnosis: DiagnosisData
  fixes?: DiagnosisFixes
  cause?: string
  headline?: string
  compact?: boolean
  className?: string
}) {
  const confirm = useConfirm()
  const w = describe(d)
  const known = isKnown(d)
  const title = headline ?? w.headline
  if (compact) return <span className={className}>{headline ?? (known ? w.headline : d.raw)}</span>
  // What the diagnosis says in words; with none, the raw error stands in.
  const said = cause || (known ? w.cause : undefined)
  const p = d.params ?? {}
  const buttons = w.fixes.flatMap((f) => {
    if (f === "owner") {
      return p.owner_source_kind && p.owner_source_id
        ? [
            <Button key={f} size="sm" variant="outline" asChild>
              <Link to={sourcesLink(p.owner_source_kind, p.owner_source_id)}>Open {p.owner_source_name}</Link>
            </Button>,
          ]
        : []
    }
    if (f === "off") {
      const off = fixes.turnOff
      return off
        ? [
            <Button
              key={f}
              size="sm"
              variant="ghost"
              onClick={async () => {
                const ok = await confirm({
                  title: `Turn off ${off.name}?`,
                  body: <p>It stops until you turn it on again. Its settings stay.</p>,
                  confirmLabel: "Turn off",
                })
                if (ok) off.run()
              }}
            >
              Turn off
            </Button>,
          ]
        : []
    }
    const focus = fixes.focus
    return focus
      ? [
          <Button key={f} size="sm" onClick={() => focus(f)}>
            {fixLabels[f]}
          </Button>,
        ]
      : []
  })
  return (
    <div
      role="group"
      aria-label={title}
      className={cn(
        "flex flex-col gap-2 rounded-lg border border-destructive/40 bg-destructive/5 p-3 text-sm",
        className,
      )}
    >
      <Status
        tone={statusWords.failing.tone}
        label={<span className="font-medium">{title}</span>}
        className="sm:whitespace-normal"
      />
      {said ? <p className="break-words text-foreground/80">{said}</p> : <p className="font-mono text-xs break-all">{d.raw}</p>}
      <div className="flex flex-wrap items-center gap-2">
        {buttons}
        {said && said !== d.raw && (
          <details className="group ml-auto min-w-0 max-w-full text-xs text-muted-foreground">
            <summary className="flex cursor-pointer list-none items-center gap-1 hover:text-foreground">
              <ChevronRight aria-hidden className="size-3.5 transition-transform group-open:rotate-90" />
              Technical details
            </summary>
            <p className="mt-1 font-mono break-all">{d.raw}</p>
          </details>
        )}
      </div>
    </div>
  )
}

/**
 * A Test's answer: a tick and what it found (`passed` replaces the server's words), or the failure
 * as a diagnosis whose `fixes` point at the form's fields.
 */
export function TestOutcome({ answer, passed, fixes }: { answer: TestAnswer; passed?: ReactNode; fixes?: DiagnosisFixes }) {
  if (!answer.ok) return <Diagnosis diagnosis={answer.diagnosis} cause={answer.cause} headline={answer.headline} fixes={fixes} />
  return (
    <p className="flex items-start gap-2 text-sm">
      <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" />
      <span className="min-w-0 break-words">{passed ?? answer.message}</span>
    </p>
  )
}
