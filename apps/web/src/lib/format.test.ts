import { describe, expect, it } from "vitest"

import { initials } from "@/components/panel/user-menu"
import { groupSecret } from "@/app/(panel)/settings/security/totp"

import { describeUserAgent, formatBytes, splitDuration } from "./format"

describe("formatBytes", () => {
  it.each([
    [0, "0 B"],
    [1023, "1,023 B"],
    [1536, "1.5 KiB"],
    [8 * 1024 ** 3, "8 GiB"],
    [16_595_324_928, "15.5 GiB"],
    [-1, "–"],
    [Number.NaN, "–"],
  ])("%d -> %s", (n, want) => {
    expect(formatBytes(n)).toBe(want)
  })
})

describe("splitDuration", () => {
  it("splits seconds", () => {
    expect(splitDuration(90061)).toEqual({ days: 1, hours: 1, minutes: 1 })
    expect(splitDuration(-5)).toEqual({ days: 0, hours: 0, minutes: 0 })
  })
})

describe("describeUserAgent", () => {
  it.each([
    [
      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36 Edg/141.0",
      "Edge · Windows",
    ],
    [
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
      "Safari · macOS",
    ],
    ["Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", "Firefox · Linux"],
    [
      "Mozilla/5.0 (Linux; Android 15) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Mobile Safari/537.36",
      "Chrome · Android",
    ],
    ["curl/8.9.1", "curl"],
    ["", ""],
  ])("%s", (ua, want) => {
    expect(describeUserAgent(ua)).toBe(want)
  })
})

describe("initials", () => {
  it.each([
    ["Alice Smith", "AS"],
    ["alice", "A"],
    ["  Bob   van  Dyke ", "BD"],
    ["प्रिया शर्मा", "प्रिश"],
    ["", "?"],
  ])("%j -> %s", (name, want) => {
    expect(initials(name)).toBe(want)
  })
})

describe("groupSecret", () => {
  it("groups a base32 secret in fours", () => {
    expect(groupSecret("JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")).toBe("JBSW Y3DP EHPK 3PXP JBSW Y3DP EHPK 3PXP")
  })
})
