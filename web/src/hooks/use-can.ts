import { useQuery } from "@tanstack/react-query"

import { fetchSession, type Permission, type User } from "@/lib/auth"

/** The logged-in user, or undefined until the session has loaded. */
export function useSession(): User | null | undefined {
  return useQuery({
    queryKey: ["session"],
    queryFn: ({ signal }) => fetchSession(signal),
    staleTime: 60_000,
  }).data
}

/** Whether the logged-in user holds a permission. False until the session has loaded. */
export function useCan(permission: Permission): boolean {
  return useSession()?.permissions.includes(permission) ?? false
}
