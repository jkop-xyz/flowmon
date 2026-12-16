import { expect } from "vitest"

/**
 * Fails when one of `ids`, the internal IDs of the fixture (a Data Source's, say), reaches
 * what a person reads or hears: the text of `container`, or any attribute of it or of what
 * it holds (a `title`, an `aria-label`). Show the thing's name instead. A link's `href` is
 * not read, so it may carry an ID. Pass `document.body` to cover a menu in a portal.
 */
export function expectNoInternalIds(container: HTMLElement, ids: string[]) {
  const attributes = [container, ...container.querySelectorAll("*")].flatMap((el) =>
    [...el.attributes].filter((a) => a.name !== "href").map((a) => `${el.tagName.toLowerCase()}[${a.name}]=${a.value}`),
  )
  for (const id of ids) {
    expect(container.textContent ?? "", `the text shows ${id}`).not.toContain(id)
    expect(attributes.filter((a) => a.includes(id)), `an attribute holds ${id}`).toEqual([])
  }
}
