import type { InterfaceRole, InterfacesResponse, InterfaceView } from "@/lib/api"
import type { Edits } from "@/lib/edits"

/** By Interface number. */
export type Roles = Record<string, InterfaceRole>

export const namesOf = (interfaces: InterfaceView[]): Record<string, string> =>
  Object.fromEntries(interfaces.map((i) => [i.index, i.name]))

export const rolesOf = (interfaces: InterfaceView[]): Roles => Object.fromEntries(interfaces.map((i) => [i.index, i.role]))

/** The WAN Interface setup picks by itself: the suggested one, while no Interface is marked WAN. */
export function suggestion(data: InterfacesResponse, setup: boolean): Edits<InterfaceRole> {
  const suggested = data.interfaces.find((i) => i.suggestedWan)
  if (!setup || !suggested || suggested.role || data.interfaces.some((i) => i.role === "wan")) return {}
  return { [suggested.index]: { value: "wan", from: "" } }
}

/**
 * The numbers that no longer stand for the Interface they did, given the last name `known` for
 * each: the one a name left and the one it turned up under. Any other new name is a rename. A name
 * the user gave belongs to its number and never moves.
 */
export function renumbered(known: Record<string, string>, interfaces: InterfaceView[]): Set<string> {
  const moved = new Set<string>()
  for (const { index, name, source } of interfaces) {
    if (!name || source === "user" || known[index] === name) continue
    for (const [was, itsName] of Object.entries(known)) {
      if (itsName === name) moved.add(was).add(String(index))
    }
  }
  return moved
}
