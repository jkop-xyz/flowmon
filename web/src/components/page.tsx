import { useMutationState } from "@tanstack/react-query"
import { AlertTriangle, ArrowLeft, Check } from "lucide-react"
import type React from "react"
import { useEffect, useState, type ReactNode } from "react"
import { useLocation } from "react-router"

import { InfoHint, type DocsTarget } from "@/components/info-hint"
import { RefreshNote } from "@/components/refreshing"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { Skeleton } from "@/components/ui/skeleton"
import { useCan } from "@/hooks/use-can"
import { useNavigate } from "@/hooks/use-navigate"
import type { Permission } from "@/lib/auth"
import { formatAgo, formatDateTime } from "@/lib/format"
import { routeMeta } from "@/lib/navigation"
import { cn } from "@/lib/utils"

/*
 * Shared building blocks, so every screen uses the same widths, headings, fields,
 * errors and times:
 * - Every page is a Page: one width, one gap.
 * - Cards are for dashboard tiles. Every other part of a page is a Section: a heading with a
 *   hairline above, on the page background, with at most one level of rows and no box inside
 *   a row. A page's create button goes in Page's actions and a section's add in its action,
 *   both an AddButton. Figures are Stats.
 * - Inside a Section, a part with its own heading starts with a SectionHeading.
 * - Form fields are Fields (label text-sm, gap-2). Form buttons are right aligned,
 *   secondary before primary (FormActions); size "sm" inside app cards, the default size
 *   on the full-screen login and setup forms.
 * - A failed query shows QueryError; a failed form action shows FormError.
 * - "When it happened" is relative, with the full time on hover (TimeAgo).
 */

/**
 * How wide pages get: 72rem, then more on wide screens (#58), where pages lay their
 * cards out in more columns. Status banners use the same width.
 */
export const pageWidth = "max-w-6xl 3xl:max-w-[100rem] 4xl:max-w-[180rem]"

/**
 * A page's column. narrow keeps reading pages (guides, settings) at 72rem, a readable
 * width, however wide the screen.
 */
export function Page({
  children,
  className,
  narrow,
  actions,
  subject,
  facts,
  refreshing,
}: {
  children: ReactNode
  className?: string
  narrow?: boolean
  /** Buttons at the right end of the title row. */
  actions?: ReactNode
  /** What a detail page is about, as its h1 ("edge-router"), with the page's own name as a small label above it. */
  subject?: string
  /** One line of what the subject is under its title: address, status, when it was seen. Each fact is its own element. */
  facts?: ReactNode
  /** The page's queries show the previous range's data (`isPlaceholderData`): drain the colour under the title and say what is loading. */
  refreshing?: boolean
}) {
  return (
    <div
      className={cn(
        "relative mx-auto flex w-full flex-col gap-6",
        narrow ? "max-w-6xl" : pageWidth,
        refreshing && "[&>:not(:first-child):not([data-slot=refresh-note])]:stale",
        className,
      )}
      aria-busy={refreshing || undefined}
    >
      <PageTitle actions={actions} subject={subject} />
      {facts && <PageFacts>{facts}</PageFacts>}
      {children}
      {refreshing && <RefreshNote />}
    </div>
  )
}

/** The line under a detail page's title. */
function PageFacts({ children }: { children: ReactNode }) {
  return <div className="-mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">{children}</div>
}

/** The page's name beside a tile in its area's colour, after a way back for a page below another. */
function PageTitle({ actions, subject }: { actions?: ReactNode; subject?: string }) {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const { title, icon: Icon, parent } = routeMeta(pathname)
  // The router numbers the entries it adds to the tab's history. 0 is the page Flowmon was opened on (a
  // bookmark, a shared link), also after its address is replaced: nothing to go back to inside Flowmon,
  // so back is the page above it.
  const first = !(window.history.state?.idx > 0)
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      {parent && (
        <Button
          variant="ghost"
          size="icon"
          className="-ml-2 shrink-0"
          aria-label={first ? `To ${parent.title}` : "Back"}
          title={first ? `To ${parent.title}` : "Back"}
          onClick={() => (first ? navigate(parent.path) : navigate(-1))}
        >
          <ArrowLeft />
        </Button>
      )}
      <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-area text-white">
        <Icon className="size-5" />
      </span>
      {subject ? (
        <div className="flex min-w-0 flex-col">
          <span className="text-xs font-medium tracking-wide text-muted-foreground uppercase">{title}</span>
          <h1 tabIndex={-1} className="min-w-0 truncate text-xl font-semibold tracking-tight outline-none">{subject}</h1>
        </div>
      ) : (
        <h1 tabIndex={-1} className="min-w-0 truncate text-xl font-semibold tracking-tight outline-none">{title}</h1>
      )}
      {/* The actions wrap under the title when the row is too narrow, instead of squeezing it. */}
      {actions && <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

export function SectionHeading({ title, aside }: { title: ReactNode; aside?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
      <h3 className="flex items-center gap-1 text-sm font-medium">{title}</h3>
      {aside && <div className="text-xs text-muted-foreground">{aside}</div>}
    </div>
  )
}

/**
 * Shows a form but disables everything in it for a user who lacks the permission, so
 * the data stays readable and no button leads to a 403. The API enforces; this only
 * avoids dead buttons.
 */
export function WriteGate({ permission, children }: { permission: Permission; children: ReactNode }) {
  const allowed = useCan(permission)
  return (
    <fieldset disabled={!allowed} className="contents">
      {children}
    </fieldset>
  )
}

/**
 * A title and the explanation behind its (i). `hint` is the rest of the explanation. The (i) is
 * named "About <hintLabel>", which a string title gives by itself; any other title, or none, has
 * to say what the hint is about.
 */
export type Hinted =
  | { title?: ReactNode; hint?: undefined; hintDocs?: undefined; hintLabel?: undefined }
  | { title: string; hint: ReactNode; hintDocs?: DocsTarget; hintLabel?: string }
  | { title?: ReactNode; hint: ReactNode; hintDocs?: DocsTarget; hintLabel: string }

/**
 * A part of a page that is not a dashboard tile: list, table and settings pages put these
 * straight on the page background (cards are for dashboard tiles only). With a title it gets
 * a hairline above and a heading, with an optional description and the section's add button
 * at the right end of the heading row. sub is a part inside a section or an open row: a
 * smaller heading with no hairline. Without a title it has no heading or hairline: the
 * first section of a page leaves it out when the page's own title already names it.
 * The description is one short line; the rest of an explanation is the `hint`, an (i) by the
 * title (InfoHint). Below lg (not md: the sidebar leaves a 464 px column at 768) the header's actions stack under the title.
 */
export function Section({
  title,
  description,
  hint,
  hintDocs,
  hintLabel,
  action,
  sub,
  children,
  className,
}: {
  /** One short line: layout-rules.test.ts holds it to 100 characters. Anything longer is the hint. */
  description?: ReactNode
  action?: ReactNode
  sub?: boolean
  children?: ReactNode
  className?: string
} & Hinted) {
  const Heading = sub ? "h3" : "h2"
  const info = hint && (
    <InfoHint title={hintLabel ?? (title as string)} docs={hintDocs}>
      {hint}
    </InfoHint>
  )
  return (
    <section className={cn("flex flex-col gap-3", title !== undefined && !sub && "border-t pt-4", className)}>
      {(title !== undefined || description || action || info) && (
        <header className="flex flex-col gap-2 lg:flex-row lg:items-start lg:justify-between lg:gap-x-4">
          <div className="flex min-w-0 flex-col gap-1">
            {title !== undefined && (
              // The (i) sits beside the heading, not in it: the heading's name stays its title.
              <div className="flex items-center gap-1.5">
                <Heading className={cn("font-medium", sub ? "text-sm" : "text-base")}>{title}</Heading>
                {info}
              </div>
            )}
            {(description || (title === undefined && info)) && (
              <div className="max-w-[80ch] text-sm text-muted-foreground">
                {description} {title === undefined && info}
              </div>
            )}
          </div>
          {action && <div className="flex flex-wrap items-center gap-2 lg:shrink-0">{action}</div>}
        </header>
      )}
      {children}
    </section>
  )
}

export function QueryError({ title, error }: { title: string; error: Error }) {
  return (
    <Alert variant="destructive">
      <AlertTriangle />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{error.message}</AlertDescription>
    </Alert>
  )
}

export function SectionSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div className="flex flex-col gap-2">
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} className="h-8 w-full" />
      ))}
    </div>
  )
}

export function FormError({ error }: { error: Error | string | null | undefined }) {
  if (!error) return null
  return <p className="text-sm text-destructive">{typeof error === "string" ? error : error.message}</p>
}

/**
 * "Saved" beside a form's buttons for a few seconds after its save went through, so a greyed
 * Save isn't the only sign. It follows the mutation by key, so it survives the form being
 * rebuilt around the saved values. `hidden` is true while the form has new changes.
 */
export function SavedNote({ mutationKey, hidden = false }: { mutationKey: readonly unknown[]; hidden?: boolean }) {
  const at = useMutationState({ filters: { mutationKey, status: "success" }, select: (m) => m.state.submittedAt }).at(-1)
  const [mountedAt] = useState(() => Date.now())
  const [expired, setExpired] = useState<number>()
  useEffect(() => {
    if (!at) return
    const t = setTimeout(() => setExpired(at), Math.max(0, at + 4000 - Date.now()))
    return () => clearTimeout(t)
  }, [at])
  // A save from before this form appeared (or one that was already shown) is old news.
  const fresh = at !== undefined && at > mountedAt - 5000 && expired !== at
  return (
    <span role="status" className="mr-auto text-sm text-muted-foreground">
      {fresh && !hidden && (
        <span className="flex items-center gap-1">
          <Check className="size-4 text-success" /> Saved
        </span>
      )}
    </span>
  )
}

export function Field({
  id,
  label,
  hint,
  error,
  children,
}: {
  id?: string
  label: string
  hint?: ReactNode
  /** What is wrong with this field, in Flowmon's words. Put `invalid(id, error)` on the input. */
  error?: string
  children: ReactNode
}) {
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <Label htmlFor={id}>{label}</Label>
      {children}
      <FieldError id={id} error={error} />
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  )
}

/** What is wrong with one field, under it, for a field laid out without Field. Put `invalid(id, error)` on its input. */
export function FieldError({ id, error }: { id?: string; error?: string }) {
  if (!error) return null
  return (
    <p id={id && `${id}-error`} className="text-xs text-destructive">
      {error}
    </p>
  )
}

/**
 * The title and the hint of a switch or radio, for `choiceNaming` (lib/choice.ts): the control is
 * named by the title alone and described by the hint, not named by the whole label.
 */
export function ChoiceTitle({ id, children }: { id: string; children: ReactNode }) {
  return <span id={`${id}-title`}>{children}</span>
}

export function ChoiceHint({ id, className, children }: { id: string; className?: string; children: ReactNode }) {
  return (
    <span id={`${id}-hint`} className={cn("block text-xs text-muted-foreground", className)}>
      {children}
    </span>
  )
}

export function FormActions({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap items-center justify-end gap-2">{children}</div>
}

/** A past time as "3 minutes ago", with the full date and time on hover. */
export function TimeAgo({ iso, now }: { iso: string; now: number }) {
  return (
    <time dateTime={iso} title={formatDateTime(iso)}>
      {formatAgo(iso, now)}
    </time>
  )
}

/** Flowmon's mark: three streams meeting and leaving as one, on its tile. */
export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 64 64" aria-hidden className={cn("size-8 shrink-0", className)}>
      <rect width="64" height="64" rx="15" className="fill-logo-tile" />
      <g fill="none" strokeLinecap="round" strokeWidth="6">
        <path d="M10 17 C23 17 26 32 34 32" stroke="#60a5fa" />
        <path d="M10 32 L34 32" stroke="#4ade80" />
        <path d="M10 47 C23 47 26 32 34 32" stroke="#fb923c" />
        <path d="M36 32 L53 32" stroke="#ffffff" strokeWidth="8" />
      </g>
      <circle cx="36" cy="32" r="7" fill="#ffffff" />
    </svg>
  )
}

/** The one empty-state card: placeholders, 404, "nothing here yet". */
export function EmptyState({
  icon: Icon,
  title,
  children,
  action,
}: {
  icon: React.ComponentType<{ className?: string }>
  title: string
  children: ReactNode
  action?: ReactNode
}) {
  return (
    <div className="flex flex-col items-start gap-3 rounded-xl border bg-card p-6 text-card-foreground">
      <div className="flex items-center gap-2">
        <Icon className="size-4 text-muted-foreground" />
        <h2 className="font-medium">{title}</h2>
      </div>
      <div className="flex max-w-prose flex-col gap-1 text-sm text-muted-foreground">{children}</div>
      {action}
    </div>
  )
}
