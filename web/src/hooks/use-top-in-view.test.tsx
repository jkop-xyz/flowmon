// @vitest-environment jsdom
import { act, cleanup, render, screen } from "@testing-library/react"
import { afterEach, expect, it, vi } from "vitest"

import { useTopInView } from "@/hooks/use-top-in-view"

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function List({ empty }: { empty: boolean }) {
  const { atTop, mark } = useTopInView()
  return (
    <>
      <p>{atTop ? "at the top" : "scrolled"}</p>
      {!empty && <div ref={mark} data-testid="mark" />}
    </>
  )
}

it("watches the mark again when the list comes back from being empty", () => {
  let watched: Element | undefined
  let report: (inView: boolean) => void = () => {}
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      constructor(callback: (entries: unknown[]) => void) {
        report = (isIntersecting) => act(() => callback([{ isIntersecting, boundingClientRect: { top: 0 } }]))
      }
      observe(el: Element) {
        watched = el
      }
      disconnect() {}
    },
  )
  const { rerender } = render(<List empty={false} />)
  report(false)
  expect(screen.getByText("scrolled")).toBeTruthy()
  rerender(<List empty />)
  expect(screen.getByText("at the top")).toBeTruthy()
  rerender(<List empty={false} />)
  expect(watched).toBe(screen.getByTestId("mark"))
  expect(screen.getByText("at the top")).toBeTruthy()
  report(false)
  expect(screen.getByText("scrolled")).toBeTruthy()
})
