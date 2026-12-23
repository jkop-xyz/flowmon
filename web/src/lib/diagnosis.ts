import type { ReactNode } from "react"

import type { Diagnosis as DiagnosisData } from "@/lib/api"

/** A setting a fix puts the focus on. */
export type FixSetting = "port" | "address" | "credentials"

/**
 * What the page can do about a failure. Give each only where the page can act and the user may
 * (check with useCan): a viewer gets none, and sees the diagnosis alone.
 */
export type DiagnosisFixes = {
  /** Puts the focus on the setting at fault, in the form that edits it. */
  focus?: (setting: FixSetting) => void
  /** Switches the failing thing off, after asking. */
  turnOff?: { name: string; run: () => void }
}

export type Fix = FixSetting | "owner" | "off"

export type Words = { headline: string; cause: ReactNode; fixes: Fix[] }

export const fixLabels: Record<FixSetting, string> = {
  port: "Change the port",
  address: "Check the address",
  credentials: "Edit credentials",
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`

/** The words for each code, from its params. A code the web doesn't know reads as `unknown`. */
const words: Record<DiagnosisData["code"], (p: Record<string, string>, raw: string) => Words> = {
  port_in_use: (p) => {
    const port = [p.proto?.toUpperCase(), "port", p.port].filter(Boolean).join(" ")
    if (p.owner_source_id) {
      const kind = p.owner_source_kind_title ? `${p.owner_source_kind_title} source` : "Data Source"
      return {
        headline: `${port} is already used by your ${kind} ${p.owner_source_name}`,
        cause: `Two sources can't listen on one port, so this one receives nothing. Give it another port, or point its senders at ${p.owner_source_name} and delete this one.`,
        fixes: ["port", "owner", "off"],
      }
    }
    return {
      headline: `${port} is already in use`,
      cause:
        "Another program on this machine listens on it, so this source receives nothing. Give it another port, or stop the other program. Flowmon keeps trying, and starts once the port is free.",
      fixes: ["port", "off"],
    }
  },
  port_denied: (p) => ({
    headline: `Flowmon isn't allowed to listen on ${[p.proto?.toUpperCase(), "port", p.port].filter(Boolean).join(" ")}`,
    cause:
      "Ports below 1024 need rights that Flowmon doesn't have, so this source receives nothing. Give it a port from 1024 up, such as 5514, and point the senders at that. If a sender can only use this port, have Docker publish it to the higher one.",
    fixes: ["port", "off"],
  }),
  connection_refused: (p) => ({
    headline: p.host ? `Nothing answers at ${p.host}${p.port ? `:${p.port}` : ""}` : "The connection was refused",
    cause: "The machine is there, but nothing listens on that port: the service is down, or the port is wrong.",
    fixes: ["address"],
  }),
  timeout: (p) => ({
    headline: p.host ? `${p.host} didn't answer in time` : "No answer in time",
    cause:
      "The service may be down, a firewall may drop the traffic, or the address may be wrong. For SNMP, a wrong community gets no answer too.",
    fixes: ["address"],
  }),
  credentials_rejected: () => ({
    headline: "The login was refused",
    cause: "The far end refused the user name, password, token or key.",
    fixes: ["credentials"],
  }),
  dns_failed: (p) => ({
    headline: p.host ? `Couldn't find ${p.host}` : "Couldn't look up the name",
    cause: "The name doesn't resolve. Check it for typos, and that this machine's DNS server knows it.",
    fixes: ["address"],
  }),
  tls: (p) => {
    const who = p.host ? `${p.host}'s certificate` : "The certificate"
    switch (p.reason) {
      case "unknown_authority":
        return {
          headline: `${who} isn't trusted`,
          cause:
            "It is signed by an authority Flowmon doesn't know, such as a self-signed certificate. Give the server a trusted certificate, or turn off certificate checks if you trust the network.",
          fixes: ["address"],
        }
      case "expired":
        return { headline: `${who} has expired`, cause: "Renew it on the server.", fixes: [] }
      case "hostname_mismatch":
        return {
          headline: `${who} is for another name`,
          cause: "Connect with the name the certificate was made for.",
          fixes: ["address"],
        }
      default:
        return {
          headline: "The secure connection failed",
          cause: "The port may not speak TLS, or the TLS setting doesn't match the server.",
          fixes: ["address"],
        }
    }
  },
  unreachable: (p) => ({
    headline: p.host ? `Can't reach ${p.host}` : "The network can't be reached",
    cause: "This machine has no route to it. Check the address, and the network in between.",
    fixes: ["address"],
  }),
  no_lines: (p) => ({
    headline: `No lines for ${plural(Number(p.minutes) || 0, "minute")}`,
    cause:
      "Nothing arrived in that time. Check that the sender still sends here, or raise Quiet after for a sender that is quiet by nature.",
    fixes: [],
  }),
  secrets_unreadable: (p) =>
    p.generated === "true"
      ? {
          headline: "Its key can't be decrypted",
          cause:
            "secret.key changed since the key was made, so the source is off. Rotate the key, then turn the source on and give the sender the new key.",
          fixes: [],
        }
      : {
          headline: "Its passwords can't be decrypted",
          cause: "secret.key changed since they were saved, so the source is off. Enter them again.",
          fixes: ["credentials"],
        },
  unknown_kind: (p) => ({
    headline: `This version of Flowmon doesn't know ${p.kind ? `"${p.kind}" sources` : "this kind of source"}`,
    cause: "A newer Flowmon added it, so it is off. Upgrade Flowmon, or delete it.",
    fixes: [],
  }),
  unknown: (_p, raw) => ({ headline: "Something went wrong", cause: raw, fixes: [] }),
}

/** Focuses the element with id and brings it into view, for a fix that points at a setting. */
export function focusField(id: string) {
  const el = document.getElementById(id)
  el?.scrollIntoView?.({ block: "center", behavior: "smooth" })
  el?.focus({ preventScroll: true })
}

/** The headline and cause of d, in Flowmon's words. */
export function describe(d: DiagnosisData): Words {
  return (words[d.code] ?? words.unknown)(d.params ?? {}, d.raw)
}

/** Whether d has words of its own; an unknown one shows its raw text. */
export const isKnown = (d: DiagnosisData) => d.code in words && d.code !== "unknown"

/** The diagnosis of a health or test answer: its own, or its error text as an unknown one. */
export function diagnosisOf(x: {
  diagnosis?: DiagnosisData
  error?: string
  message?: string
}): DiagnosisData | undefined {
  if (x.diagnosis) return x.diagnosis
  const raw = x.error ?? x.message
  return raw ? { code: "unknown", raw } : undefined
}
