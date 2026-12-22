import { vi } from "vitest"

/** Answers matchMedia's width queries as a viewport `width` px wide would; any other query is false. */
export function stubViewport(width: number) {
  vi.stubGlobal("matchMedia", (query: string) => {
    const min = /\(min-width:\s*(\d+)px\)/.exec(query)
    const max = /\(max-width:\s*(\d+)px\)/.exec(query)
    const matches = min ? width >= Number(min[1]) : max ? width <= Number(max[1]) : false
    return { matches, media: query, addEventListener() {}, removeEventListener() {} }
  })
}

/** A phone, as the lab's `phone` width. */
export const PHONE = 390
/** A desktop, wide enough for every column. */
export const DESKTOP = 1440
