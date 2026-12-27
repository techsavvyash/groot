import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { releaseManifest } from "./release-manifest.mjs"

const source = readFileSync(new URL("../scripts/install-binary.sh", import.meta.url), "utf8")

test("manifest derives all release pins from installer", () => {
  const result = releaseManifest(source)
  assert.equal(result.schema, 1)
  assert.match(result.version, /^v\d+\.\d+\.\d+/)
  assert.deepEqual(Object.keys(result), ["schema", "version", "sha256"])
  assert.deepEqual(Object.keys(result.sha256).sort(), ["darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"])
  for (const digest of Object.values(result.sha256)) assert.match(digest, /^[0-9a-f]{64}$/)
})

test("rejects missing, duplicate and malformed declarations", () => {
  const mutations = [
    source.replace(/^version=.*$/m, ""),
    source + "\nversion=v1.0.0\n",
    source.replace(/^version=.*$/m, "version=v01.0.0"),
    source.replace(/^version=.*$/m, "version=v1.0.0-rc.1"),
    source.replace(/^version=.*$/m, "version=v1.0.0+build"),
    source.replace(/platform=darwin-arm64/, "platform=darwin-amd64"),
    source.replace(/platform=darwin-arm64/, "platform=other"),
    source.replace(/platform=darwin-arm64/, "platform =darwin-arm64"),
    source.replace(/expected='[0-9a-f]{64}'/, "expected='BAD'"),
    source + "\nplatform=linux-arm64; expected='" + "a".repeat(64) + "'\n",
  ]
  for (const mutation of mutations) assert.throws(() => releaseManifest(mutation))
})
