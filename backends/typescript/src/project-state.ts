import * as fs from "node:fs"
import * as path from "node:path"
import { createHash } from "node:crypto"

// The public CLI also reads this format (internal/project/state.go). These
// names are the only compatibility boundary for pre-v2 TypeScript projects.
const legacy = {
  operations: ".groot.json",
  families: ".groot-families.json",
  adapters: ".groot-adapters.json",
  bindings: ".groot-port-bindings.json",
  errors: ".groot-errors.json",
} as const
const ledger = ".groot-generated.json"
const stateFile = ".groot/state.json"
type Section = keyof typeof legacy
const sections = Object.keys(legacy) as Section[]
type Contents = Partial<Record<Section, unknown[]>>
type Hashes = Record<string, string>
const format = (value: unknown) => JSON.stringify(value, null, 2) + "\n"
const sum = (text: string) => createHash("sha256").update(text).digest("hex")
const sorted = (record: Hashes) => Object.fromEntries(Object.keys(record).sort().map(k => [k, record[k]]))
const invalid = () => new Error("invalid .groot/state.json. Restore the committed generator state")

function hashes(value: unknown): Hashes {
  if (!value || typeof value !== "object" || Array.isArray(value) ||
      Object.values(value).some(hash => typeof hash !== "string" || !/^[a-f0-9]{64}$/.test(hash))) throw invalid()
  return value as Hashes
}

function readFile(root: string, name: string) {
  const file = path.join(root, name)
  const stat = fs.lstatSync(file, { throwIfNoEntry: false })
  if (!stat) return undefined
  if (!stat.isFile()) throw new Error("expected regular generator file: " + name)
  return fs.readFileSync(file, "utf8")
}

// Direct native generators also write state, outside the Go planner's
// staged transactions. Publish a complete document in one same-filesystem
// rename so an interrupted write can't truncate all ownership records.
function publish(root: string, before: string | undefined, text: string) {
  const directory = path.join(root, ".groot")
  const tmp = path.join(directory, "tmp")
  fs.mkdirSync(directory, { recursive: true })
  if (!fs.lstatSync(directory).isDirectory()) throw new Error("expected project directory .groot")
  const made = fs.mkdirSync(tmp, { recursive: true, mode: 0o700 })
  if (!fs.lstatSync(tmp).isDirectory()) throw new Error("expected project directory .groot/tmp")
  const stage = fs.mkdtempSync(path.join(tmp, "state-"))
  try {
    const staged = path.join(stage, "state.json")
    fs.writeFileSync(staged, text, { flag: "wx" })
    if (readFile(root, stateFile) !== before) throw new Error("generator state changed during generation")
    fs.renameSync(staged, path.join(root, stateFile))
  } finally {
    fs.rmSync(stage, { recursive: true, force: true })
    if (made) {
      try { fs.rmdirSync(tmp) }
      catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "ENOTEMPTY") throw error
      }
    }
  }
}

// Keep section hashes separate from generated source ownership. Reading a
// project never re-hashes an edited source file or silently migrates a ledger.
export function openState(root: string, repair = false) {
  const dir = fs.lstatSync(path.join(root, ".groot"), { throwIfNoEntry: false })
  if (dir && !dir.isDirectory()) throw new Error("expected project directory .groot")
  const data = readFile(root, stateFile)
  const old = readFile(root, ledger)
  const inputs = sections.map(key => [key, readFile(root, legacy[key])] as const)
  const split = old !== undefined || inputs.some(([, text]) => text !== undefined)
  const contents: Contents = {}
  const changed = new Set<Section>()
  let generatedFiles: Hashes = {}
  let sectionHashes: Hashes = {}
  if (data !== undefined) {
    if (split) throw new Error("mixed generator state. Restore one complete project layout")
    const parsed = JSON.parse(data)
    const allowed = new Set<string>(["version", "generatedFiles", "sectionHashes", ...sections])
    if (parsed?.version !== 1 || Object.keys(parsed).some(key => !allowed.has(key))) throw invalid()
    generatedFiles = hashes(parsed.generatedFiles)
    sectionHashes = hashes(parsed.sectionHashes)
    for (const name of sections) {
      if (Object.hasOwn(parsed, name)) contents[name] = parsed[name]
    }
    if (!contents.operations || Object.keys(sectionHashes).some(name => !Object.hasOwn(contents, name))) throw invalid()
  } else if (split) {
    generatedFiles = old === undefined ? {} : hashes(JSON.parse(old))
    for (const [name, text] of inputs) {
      const file = legacy[name]
      const hash = generatedFiles[file]
      delete generatedFiles[file]
      if (hash) sectionHashes[name] = hash
      if (text === undefined && (!hash || repair && name === "operations")) continue
      if (text === undefined || old !== undefined && sum(text) !== hash)
        throw new Error("generated file modified: " + file)
      contents[name] = JSON.parse(text)
    }
  }
  for (const name of sections) {
    const items = contents[name]
    if (items === undefined) continue
    if (!Array.isArray(items)) throw invalid()
    if (data !== undefined && sum(format(items)) !== sectionHashes[name])
      throw new Error("generated file modified: .groot/state.json (" + name + ")")
  }
  for (const name of Object.keys(generatedFiles)) {
    if (!name.startsWith("src/") || name.includes("\\") || path.posix.normalize(name) !== name) throw invalid()
  }
  return {
    exists: data !== undefined || old !== undefined,
    generatedFiles,
    hasLegacySections: split,
    operationsHash: sectionHashes.operations,
    hasOperations: contents.operations !== undefined,
    read<T>(name: Section): T[] {
      return (contents[name] ?? []) as T[]
    },
    set(name: Section, value: unknown[]) {
      contents[name] = value
      changed.add(name)
      sectionHashes[name] = sum(format(value))
    },
    save(write: (file: string, data: string) => void) {
      if (!contents.operations) throw invalid()
      if (split) {
        // Keep the original key order on a no-op legacy wire.
        const files = old === undefined ? {} : hashes(JSON.parse(old))
        for (const file of Object.keys(files)) {
          if (file.startsWith("src/") && !(file in generatedFiles)) delete files[file]
        }
        Object.assign(files, generatedFiles)
        for (const name of sections) {
          if (!contents[name]) continue
          const text = format(contents[name])
          if (changed.has(name) && readFile(root, legacy[name]) !== text) write(path.join(root, legacy[name]), text)
          files[legacy[name]] = sectionHashes[name] ?? sum(text)
        }
        if (format(files) !== old) write(path.join(root, ledger), format(files))
        return
      }
      const ordered = Object.fromEntries(sections.map(name => [name, contents[name]]))
      const text = format({ version: 1, ...ordered, sectionHashes: sorted(sectionHashes), generatedFiles: sorted(generatedFiles) })
      if (text !== data) publish(root, data, text)
    },
  }
}
