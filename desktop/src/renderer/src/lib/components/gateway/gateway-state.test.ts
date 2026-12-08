import { describe, expect, it } from "vitest"
import {
  connectionsFor,
  exposeBlockReason,
  grantsFor,
  isIpLiteral,
  isLoopbackAddress,
  isUnspecifiedHost,
  validateAdvertisedHost,
  validateContainerUser,
  validateListenAddress,
} from "./gateway-state.js"
import { grant } from "./test-support.js"

const ref = { workspaceId: "api", context: "default", expectedUid: "u1" }

describe("isLoopbackAddress", () => {
  it.each([
    "127.0.0.1:22022",
    "127.1.2.3:2200",
    "[::1]:22022",
    "[0:0:0:0:0:0:0:1]:22022",
    "[0000::0001]:22022",
    "[::ffff:127.0.0.1]:22022",
    "localhost:22022",
  ])("treats %s as loopback", (address) =>
    expect(isLoopbackAddress(address)).toBe(true),
  )
  it.each([
    "192.168.1.20:22022",
    "0.0.0.0:22022",
    "[::]:22022",
    "[::ffff:192.168.1.20]:22022",
    undefined,
    "",
  ])("does not treat %s as loopback", (address) =>
    expect(isLoopbackAddress(address)).toBe(false),
  )
})

describe("isUnspecifiedHost", () => {
  it.each(["0.0.0.0", "::", "[::]", "0:0:0:0:0:0:0:0", "[0::0]"])(
    "treats %s as unspecified",
    (host) => expect(isUnspecifiedHost(host)).toBe(true),
  )
  it.each(["192.168.1.20", "::1", "devbox.example.net"])(
    "does not treat %s as unspecified",
    (host) => expect(isUnspecifiedHost(host)).toBe(false),
  )
})

describe("isIpLiteral", () => {
  it.each(["10.0.0.5", "::1", "0:0:0:0:0:0:0:1", "fe80::1"])(
    "accepts %s",
    (host) => expect(isIpLiteral(host)).toBe(true),
  )
  it.each(["999.1.2.3", "1.2.3", "devbox", "fe80::1%eth0", "[::1]"])(
    "rejects %s",
    (host) => expect(isIpLiteral(host)).toBe(false),
  )
})

describe("validateListenAddress", () => {
  it("accepts IPv4 and bracketed IPv6 with a valid port", () => {
    expect(validateListenAddress("192.168.1.20:22022")).toBeNull()
    expect(validateListenAddress("[::1]:1024")).toBeNull()
    expect(validateListenAddress("0.0.0.0:65535")).toBeNull()
  })
  it.each([
    "10.0.0.1",
    "10.0.0.1:",
    "10.0.0.1:abc",
    "10.0.0.1:1023",
    "10.0.0.1:65536",
    "10.0.0.1:2222",
    ":22022",
  ])("rejects %s", (value) =>
    expect(validateListenAddress(value)).not.toBeNull(),
  )
})

describe("validateAdvertisedHost", () => {
  it("accepts names and IPs", () => {
    expect(validateAdvertisedHost("devbox.example.net")).toBeNull()
    expect(validateAdvertisedHost("203.0.113.5")).toBeNull()
  })
  it.each(["2001:db8::1", "fe80::1234", "2001:db8:0:0:0:0:0:5"])(
    "accepts the bare IPv6 address %s",
    (value) => expect(validateAdvertisedHost(value)).toBeNull(),
  )
  it.each(["0.0.0.0", "::", "[::]", "host:22", "a b", "host/path"])(
    "rejects %s",
    (value) => expect(validateAdvertisedHost(value)).not.toBeNull(),
  )
})

describe("validateContainerUser", () => {
  it.each(["root", " Root ", "0"])("rejects %s", (user) =>
    expect(validateContainerUser(user)).not.toBeNull(),
  )
  it.each(["dev", "vscode", "1000"])("allows %s", (user) =>
    expect(validateContainerUser(user)).toBeNull(),
  )
})

describe("workspace filtering", () => {
  it("keeps only the grants and connections of this context and UID", () => {
    const mine = grant()
    const grants = [
      mine,
      grant({ id: "g2", context: "work" }),
      grant({ id: "g3", workspaceUid: "u2" }),
    ]
    expect(grantsFor(grants, ref)).toEqual([mine])
    const base = {
      fingerprint: "f",
      remoteAddress: "r",
      startedAt: "t",
      phase: "connected",
    }
    const connections = [
      {
        ...base,
        id: "c1",
        grantId: mine.id,
        context: "default",
        workspaceUid: "u1",
      },
      { ...base, id: "c2", grantId: "g2", context: "work", workspaceUid: "u1" },
      {
        ...base,
        id: "c3",
        grantId: "unknown",
        context: "default",
        workspaceUid: "u1",
      },
    ]
    expect(connectionsFor(connections, ref, [mine]).map((c) => c.id)).toEqual([
      "c1",
    ])
  })
})

describe("exposeBlockReason", () => {
  it("needs a listener and a non-revoked grant", () => {
    expect(exposeBlockReason(false, [grant()])).toContain("listener")
    expect(exposeBlockReason(true, [])).toContain("key grant")
    expect(exposeBlockReason(true, [grant({ state: "revoked" })])).toContain(
      "key grant",
    )
    expect(
      exposeBlockReason(true, [grant({ state: "workspace-disabled" })]),
    ).toBeNull()
  })
})
