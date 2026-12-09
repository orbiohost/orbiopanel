import { describe, expect, it } from "vitest"

import { initialJobState, MAX_LINES, parseEvent, reduceJob, type JobEvent } from "./job-events"

const log = (id: number, line = `line ${id}`): JobEvent => ({
  type: "log",
  id,
  at: "2026-12-08T10:00:00Z",
  level: "info",
  line,
})

describe("parseEvent", () => {
  it("parses log and status events", () => {
    expect(
      parseEvent('{"type":"log","id":3,"at":"2026-12-08T10:00:00Z","level":"warn","line":"hi"}'),
    ).toEqual({
      type: "log",
      id: 3,
      at: "2026-12-08T10:00:00Z",
      level: "warn",
      line: "hi",
    })
    expect(parseEvent('{"type":"status","status":"running","progress":40}')).toEqual({
      type: "status",
      status: "running",
      progress: 40,
      error: undefined,
    })
  })

  it.each([
    "",
    "not json",
    "null",
    "[]",
    '{"type":"log","id":"1","line":"x"}',
    '{"type":"log","id":1}',
    '{"type":"status"}',
    '{"type":"other","status":"running"}',
    "x".repeat(70_000),
    42,
  ])("drops malformed input %#", (raw) => {
    expect(parseEvent(raw)).toBeNull()
  })
})

describe("reduceJob", () => {
  it("appends logs in order and skips replays", () => {
    let s = reduceJob(initialJobState, log(1))
    s = reduceJob(s, log(2))
    s = reduceJob(s, log(2)) // duplicate from history + live overlap
    s = reduceJob(s, log(1))
    expect(s.logs.map((l) => l.id)).toEqual([1, 2])
    expect(s.lastId).toBe(2)
  })

  it("normalises unknown levels and clamps progress", () => {
    let s = reduceJob(initialJobState, { type: "log", id: 1, at: "", level: "debug", line: "x" })
    expect(s.logs[0]?.level).toBe("info")
    s = reduceJob(s, { type: "status", status: "running", progress: 250 })
    expect(s.progress).toBe(100)
    s = reduceJob(s, { type: "status", status: "running", progress: -5 })
    expect(s.progress).toBe(0)
  })

  it("ignores unknown statuses and fills progress on success", () => {
    let s = reduceJob(initialJobState, { type: "status", status: "exploded" })
    expect(s.status).toBe("queued")
    s = reduceJob(s, { type: "status", status: "succeeded" })
    expect(s).toMatchObject({ status: "succeeded", progress: 100 })
  })

  it("keeps the error message of a failed job", () => {
    const s = reduceJob(initialJobState, {
      type: "status",
      status: "failed",
      progress: 60,
      error: "agent unreachable",
    })
    expect(s).toMatchObject({ status: "failed", progress: 60, error: "agent unreachable" })
  })

  it("caps memory: keeps the newest MAX_LINES lines and truncates long lines", () => {
    let s = initialJobState
    for (let i = 1; i <= MAX_LINES + 10; i++) s = reduceJob(s, log(i))
    expect(s.logs).toHaveLength(MAX_LINES)
    expect(s.logs[0]?.id).toBe(11)
    s = reduceJob(s, log(MAX_LINES + 11, "y".repeat(10_000)))
    expect(s.logs.at(-1)?.line).toHaveLength(4000)
  })
})
