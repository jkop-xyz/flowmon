import type { InterfaceRole, InterfacesResponse } from "@/lib/api"

/** By Interface number. */
export type Roles = Record<number, InterfaceRole>

/**
 * The Interface Roles the person picked and hasn't saved. undefined while they have picked none:
 * setup then still shows its suggestion.
 */
export type RolePicks = Roles | undefined

/** The WAN Interface setup picks by itself: the suggested one, while no Interface is marked WAN. */
function suggestion(data: InterfacesResponse, setup: boolean): Roles {
  const suggested = data.interfaces.find((i) => i.suggestedWan)
  if (!setup || !suggested || suggested.role || data.interfaces.some((i) => i.role === "wan")) return {}
  return { [suggested.index]: "wan" }
}

/** The role each listed Interface shows: the person's pick, else setup's suggestion, else the saved one. */
export function shownRoles(data: InterfacesResponse, picks: RolePicks, setup: boolean): Roles {
  const over = picks ?? suggestion(data, setup)
  return Object.fromEntries(data.interfaces.map((i) => [i.index, over[i.index] ?? i.role]))
}

/**
 * The picks after `role` was picked for `index`. The first one takes setup's suggestion along as
 * a pick, so it neither goes away nor moves to another Interface from then on.
 */
export function pickRole(data: InterfacesResponse, picks: RolePicks, setup: boolean, index: number, role: InterfaceRole): Roles {
  return { ...(picks ?? suggestion(data, setup)), [index]: role }
}

/** What is left of `edits` once `sent` is saved: what was changed again meanwhile. */
export function unsaved<V>(edits: Record<number, V>, sent: Record<number, V>): Record<number, V> {
  return Object.fromEntries(Object.entries(edits).filter(([index, v]) => sent[Number(index)] !== v))
}
