/** Settings pages that moved or were renamed. Old bookmarks and links in older messages land on the new page. */
export const oldUrlRedirects: { from: string; to: string }[] = [
  { from: "/settings/collector", to: "/exporters" },
  { from: "/settings/learning-period", to: "/notifications/rules" },
  { from: "/settings/databases", to: "/settings/stores" },
]
