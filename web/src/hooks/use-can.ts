import { useQuery } from "@tanstack/react-query"

import { type Permission, type User } from "@/lib/auth"
import { sessionQuery } from "@/lib/queries"

/** The logged-in user, or undefined until the session has loaded. */
export function useSession(): User | null | undefined {
  return useQuery(sessionQuery()).data
}

/** Whether the logged-in user holds a permission. False until the session has loaded. */
export function useCan(permission: Permission): boolean {
  return useSession()?.permissions.includes(permission) ?? false
}
