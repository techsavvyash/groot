import { readFileSync, mkdirSync, writeFileSync } from "node:fs"
import { dirname, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const platforms = ["darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64"]
const semver = /^v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/

export function releaseManifest(installer) {
  const versions = [...installer.matchAll(/^\s*version\s*=\s*(.*)$/gm)]
  if (versions.length !== 1 || !semver.test(versions[0][1])) throw new Error("Invalid installer version")
  const assignments = [...installer.matchAll(/\bplatform\s*=/g)]
  const entries = [...installer.matchAll(/\bplatform=([a-z0-9-]+); expected='([^']*)'/g)]
  if (assignments.length !== 4 || entries.length !== 4) throw new Error("Invalid installer platform declarations")
  const pins = new Map()
  for (const [, platform, digest] of entries) {
    if (!platforms.includes(platform) || pins.has(platform) || !/^[0-9a-f]{64}$/.test(digest)) {
      throw new Error("Invalid installer platform or checksum")
    }
    pins.set(platform, digest)
  }
  if (pins.size !== platforms.length) throw new Error("Missing installer platform")
  return { schema: 1, version: versions[0][1], sha256: Object.fromEntries(platforms.map(p => [p, pins.get(p)])) }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (process.argv.length !== 4) throw new Error("Usage: node release-manifest.mjs INSTALLER OUTPUT")
  const manifest = releaseManifest(readFileSync(process.argv[2], "utf8"))
  mkdirSync(dirname(process.argv[3]), { recursive: true })
  writeFileSync(process.argv[3], JSON.stringify(manifest, null, 2) + "\n")
}
