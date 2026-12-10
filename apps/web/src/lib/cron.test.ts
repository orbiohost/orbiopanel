import { describe, expect, it } from "vitest"

import { describeSchedule, presetFor } from "./cron"
import { cronJobSchema } from "./schemas"

describe("cron schedules", () => {
  it("recognises presets whatever the spacing", () => {
    expect(presetFor("*/15 * * * *")).toBe("every_15_minutes")
    expect(presetFor("  0   3 * *  0 ")).toBe("weekly")
    expect(presetFor("0 4 * * *")).toBeUndefined()
  })

  it("describes presets and macros", () => {
    expect(describeSchedule("0 3 1 * *")).toBe("preset_monthly")
    expect(describeSchedule("@Midnight")).toBe("macro_daily")
    expect(describeSchedule("@annually")).toBe("macro_yearly")
    expect(describeSchedule("5 4 * * 1-5")).toBeUndefined()
  })
})

describe("cronJobSchema", () => {
  const ok = {
    schedule: "*/5 * * * *",
    command: "wp cron event run --due-now",
    enabled: true,
    notify_on_failure: false,
  }

  it("accepts a job and trims it", () => {
    expect(cronJobSchema.parse({ ...ok, command: "  php x.php  " }).command).toBe("php x.php")
  })

  it("refuses multi-line or overlong commands and empty schedules", () => {
    expect(cronJobSchema.safeParse({ ...ok, command: "a\nb" }).success).toBe(false)
    expect(cronJobSchema.safeParse({ ...ok, command: "x".repeat(4097) }).success).toBe(false)
    expect(cronJobSchema.safeParse({ ...ok, schedule: " " }).success).toBe(false)
    expect(cronJobSchema.safeParse({ ...ok, schedule: "* * * *\n* * * * * id" }).success).toBe(false)
  })
})
