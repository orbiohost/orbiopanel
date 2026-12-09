import { cleanup } from "@testing-library/react"
import { afterEach } from "vitest"

afterEach(() => {
  cleanup()
})

// jsdom lacks these; Radix and next-themes call them. The DOM types claim
// they always exist, so look them up through a partial view.
const win = window as Partial<Pick<Window, "matchMedia">>
win.matchMedia ??= (query: string) => ({
  matches: false,
  media: query,
  onchange: null,
  addEventListener: () => undefined,
  removeEventListener: () => undefined,
  // next-themes still calls the legacy listener API, so the mock must offer it.
  // eslint-disable-next-line @typescript-eslint/no-deprecated -- mocking what a dependency calls
  addListener: () => undefined,
  // eslint-disable-next-line @typescript-eslint/no-deprecated -- as above
  removeListener: () => undefined,
  dispatchEvent: () => false,
})

class NoopObserver {
  observe() {
    return undefined
  }
  unobserve() {
    return undefined
  }
  disconnect() {
    return undefined
  }
}
const g = globalThis as Partial<Pick<typeof globalThis, "ResizeObserver">>
g.ResizeObserver ??= NoopObserver as unknown as typeof ResizeObserver

type ElementShims = Partial<Pick<Element, "scrollIntoView" | "hasPointerCapture" | "releasePointerCapture">>
const proto = Element.prototype as ElementShims
proto.scrollIntoView ??= () => undefined
proto.hasPointerCapture ??= () => false
proto.releasePointerCapture ??= () => undefined
