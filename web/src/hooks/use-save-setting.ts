import { useQueryClient } from "@tanstack/react-query"

import { saveSettings } from "@/lib/api"
import { settingsQuery, ssoSettingsQuery } from "@/lib/queries"
import { useSaveMutation } from "@/lib/query-client"

/** Saves one setting; `name` keys it so its form's SavedNote can follow it. The form says "Saved" itself, so there is no success toast. */
export function useSaveSetting(name: string, feedback: { failed: string; show?: string }) {
  const client = useQueryClient()
  return useSaveMutation({
    mutationKey: ["settings", name],
    mutationFn: saveSettings,
    onSuccess: (s, change) => {
      client.setQueryData(settingsQuery().queryKey, s)
      // The redirect URL of single sign-on, a row of the same page, is built from it.
      if (change.publicUrl !== undefined) void client.invalidateQueries({ queryKey: ssoSettingsQuery().queryKey })
    },
  }, { success: null, ...feedback })
}
