import { expect } from "vitest"

/** A Data Source ID as the server makes them (internal/datasource): 16 hex characters. */
const internalId = /\b[0-9a-f]{16}\b/

/** Fails when an internal ID reaches the text a person reads (#312): show the thing's name instead. */
export function expectNoInternalIds(container: HTMLElement) {
  expect(container.textContent ?? "").not.toMatch(internalId)
}
