import * as fs from "node:fs"
import * as path from "node:path"
import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import * as Redacted from "effect/Redacted"
import * as Semaphore from "effect/Semaphore"
import type * as Scope from "effect/Scope"
import { parseAllDocuments, isAlias, isMap, isScalar, isSeq } from "yaml"

export type Kind =
  "string" | "bool" | "int" | "int64" | "duration" | "enum" | "provider"
export interface Definition {
  readonly key: string
  readonly type: Kind
  readonly default?: string | number | boolean
  readonly min?: number
  readonly max?: number
  readonly required?: boolean
  readonly sensitive?: boolean
  readonly lifecycle: "startup" | "reloadable"
  readonly values?: readonly string[]
  readonly aliases?: readonly string[]
  readonly description?: string
  readonly when?: { readonly key: string; readonly equals: string }
}
type Options = Omit<Definition, "key" | "type" | "lifecycle"> & {
  readonly lifecycle?: Definition["lifecycle"]
}
export interface Key<T> {
  readonly definition: Definition
  readonly _type?: T
  validate?(value: T): boolean
}
function field<T>(type: Kind, key: string, options: Options = {}): Key<T> {
  return Object.freeze({
    definition: Object.freeze({
      ...options,
      ...(options.values ? { values: Object.freeze([...options.values]) } : {}),
      ...(options.aliases
        ? { aliases: Object.freeze([...options.aliases]) }
        : {}),
      ...(options.when ? { when: Object.freeze({ ...options.when }) } : {}),
      key,
      type,
      lifecycle: options.lifecycle ?? "startup",
    }),
  })
}
type Result<T, O> =
  | (O extends { readonly sensitive: true } ? Redacted.Redacted<T> : T)
  | (O extends { readonly when: unknown }
      ? undefined
      : O extends { readonly required: true } | { readonly default: unknown }
        ? never
        : undefined)
export function string<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<string, O>> {
  return field("string", key, options)
}
export function integer<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<number, O>> {
  return field("int", key, options)
}
export function int64<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<bigint, O>> {
  return field("int64", key, options)
}
export function boolean<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<boolean, O>> {
  return field("bool", key, options)
}
/** Durations are returned in nanoseconds. */
export function duration<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<number, O>> {
  return field("duration", key, options)
}
export function secret<const O extends Options = {}>(
  key: string,
  options?: O,
): Key<Result<Redacted.Redacted<string>, Omit<O, "sensitive">>> {
  return field("string", key, { ...options, sensitive: true })
}
export function enumeration<
  const V extends readonly [string, ...string[]],
  const O extends Options & { readonly values: V },
>(key: string, options: O): Key<Result<O["values"][number], O>> {
  return field("enum", key, options)
}
export { enumeration as enum }
export function provider<
  const V extends readonly [string, ...string[]],
  const O extends Options & { readonly values: V },
>(key: string, options: O): Key<Result<O["values"][number], O>> {
  return field("provider", key, options)
}
/** Add a value predicate; validation errors never contain the rejected value. */
export function refine<T>(
  key: Key<T>,
  validate: (value: T) => boolean,
): Key<T> {
  return Object.freeze({ ...key, validate })
}
type Fields = Readonly<Record<string, Key<unknown>>>
export type Values<F extends Fields> = {
  readonly [K in keyof F]: F[K] extends Key<infer T> ? T : never
}
export interface Group<F extends Fields> {
  readonly prefix: string
  readonly fields: F
  readonly definitions: readonly Definition[]
}
export function group<const F extends Fields>(
  prefix: string,
  fields: F,
): Group<F> {
  if (!/^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/.test(prefix))
    throw new Error("invalid configuration prefix")
  const definitions = Object.values(fields).map(({ definition }) => {
    if (definition.sensitive && definition.default !== undefined)
      throw new Error("sensitive defaults are not allowed")
    if (
      definition.type === "provider" &&
      (definition.lifecycle !== "startup" || definition.sensitive)
    )
      throw new Error("provider must be non-sensitive and startup-only")
    return Object.freeze({
      ...definition,
      key: `${prefix}.${definition.key}`,
      ...(definition.aliases
        ? {
            aliases: Object.freeze(
              definition.aliases.map((a) =>
                a.startsWith("GROOT_") ? a : `${prefix}.${a}`,
              ),
            ),
          }
        : {}),
    })
  })
  if (new Set(definitions.map((d) => d.key)).size !== definitions.length)
    throw new Error("duplicate configuration key")
  return Object.freeze({
    prefix,
    fields: Object.freeze({ ...fields }),
    definitions: Object.freeze(definitions),
  })
}
type UnionToIntersection<U> = (
  U extends unknown ? (arg: U) => void : never
) extends (arg: infer I) => void
  ? I
  : never
/** Combine groups so conditional requirements can reference other groups. Field names must be distinct. */
export function combine<const G extends readonly Group<Fields>[]>(
  ...groups: G
): Group<UnionToIntersection<G[number]["fields"]> & Fields> {
  const fields: Record<string, Key<unknown>> = {},
    definitions: Definition[] = []
  for (const group of groups) {
    for (const [name, key] of Object.entries(group.fields)) {
      if (name in fields) throw new Error(`duplicate field name ${name}`)
      fields[name] = key
    }
    definitions.push(...group.definitions)
  }
  if (new Set(definitions.map((d) => d.key)).size !== definitions.length)
    throw new Error("duplicate configuration key")
  return Object.freeze({
    prefix: "",
    fields: Object.freeze(fields) as UnionToIntersection<G[number]["fields"]> &
      Fields,
    definitions: Object.freeze(definitions),
  })
}
export class ConfigError extends Error {
  override readonly name = "ConfigError"
}
export interface Explanation { readonly key: string; readonly value: unknown; readonly present: boolean; readonly source: string; readonly sensitive: boolean }
export interface ConfigService<F extends Fields> {
  readonly snapshot: Effect.Effect<Values<F>>
  readonly explain: (key: string) => Effect.Effect<Explanation | undefined>
  readonly pin: Effect.Effect<ConfigService<F>>
  readonly definitions: readonly Definition[]
  readonly fieldKeys: Readonly<Record<keyof F, string>>
}
export interface ConfigStore<F extends Fields> {
  readonly service: ConfigService<F>
  readonly reload: Effect.Effect<Values<F>, ConfigError>
}
export interface Sources {
  readonly strict?: boolean
  readonly directory?: string
  readonly environment?: string
  readonly env?: Readonly<Record<string, string | undefined>>
  readonly external?: Effect.Effect<Readonly<Record<string, unknown>>, unknown>
}
const lookup = (obj: unknown, key: string): unknown =>
  key
    .split(".")
    .reduce<unknown>(
      (v, k) =>
        v && typeof v === "object" && !Array.isArray(v)
          ? (v as Record<string, unknown>)[k]
          : undefined,
      obj,
    )
function durationValue(value: unknown): number {
  if (value === "0") return 0
  if (
    typeof value !== "string" ||
    !/^(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+$/.test(value)
  )
    throw new Error("invalid duration")
  let result = 0
  for (const match of value.matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g))
    result +=
      Number(match[1]) *
      (
        {
          ns: 1,
          us: 1e3,
          µs: 1e3,
          ms: 1e6,
          s: 1e9,
          m: 60e9,
          h: 3600e9,
        } as Record<string, number>
      )[match[2]!]!
  if (!Number.isSafeInteger(result)) throw new Error("invalid duration")
  return result
}
function convert(d: Definition, raw: unknown): unknown {
  if (raw === undefined || raw === null || (raw === "" && d.required)) {
    if (d.required) throw new Error("required value is missing")
    return undefined
  }
  let result: unknown
  switch (d.type) {
    case "bool":
      if (raw === true || raw === "true") result = true
      else if (raw === false || raw === "false") result = false
      else throw new Error("expected boolean")
      break
    case "int64": {
      if (typeof raw === "number" && !Number.isSafeInteger(raw))
        throw new Error("expected exact integer")
      if (
        typeof raw !== "bigint" &&
        typeof raw !== "number" &&
        (typeof raw !== "string" || !/^[+-]?\d+$/.test(raw))
      )
        throw new Error("expected integer")
      const n = BigInt(raw as string | number | bigint)
      if (
        n < -(1n << 63n) ||
        n > (1n << 63n) - 1n ||
        (d.min !== undefined && n < BigInt(d.min)) ||
        (d.max !== undefined && n > BigInt(d.max))
      )
        throw new Error("outside allowed range")
      result = n
      break
    }
    case "int":
      if (
        typeof raw !== "number" &&
        typeof raw !== "bigint" &&
        (typeof raw !== "string" || !/^[+-]?\d+$/.test(raw))
      )
        throw new Error("expected integer")
      result = Number(raw)
      if (!Number.isSafeInteger(result))
        throw new Error("expected safe integer")
      break
    case "duration":
      result = durationValue(raw)
      break
    default:
      if (typeof raw !== "string") throw new Error("expected string")
      result = raw
      if (
        (d.type === "enum" || d.type === "provider") &&
        !d.values?.includes(raw)
      )
        throw new Error("invalid selection")
  }
  if (
    typeof result === "number" &&
    ((d.min !== undefined && result < d.min) ||
      (d.max !== undefined && result > d.max))
  )
    throw new Error("outside allowed range")
  return d.sensitive ? Redacted.make(result) : result
}
function readFiles(sources: Sources): unknown[] {
  const directory = sources.directory ?? "config",
    env =
      sources.environment ??
      ((sources.env ?? process.env).GROOT_ENV || "development")
  if (env === "local" || env === "default" || !/^[a-z][a-z0-9_-]*$/.test(env))
    throw new ConfigError("invalid environment name")
  return [
    "default.yaml",
    `${env}.yaml`,
    ...(env === "development" ? ["local.yaml"] : []),
  ].map((file) => {
    const full = path.join(directory, file)
    if (!fs.existsSync(full)) return {}
    const documents = parseAllDocuments(fs.readFileSync(full, "utf8"), { intAsBigInt: true, logLevel: "silent" })
    if (documents.length > 1) throw new ConfigError(`invalid configuration file ${file}`)
    const document = documents[0]
    if (!document) return {}
    if (document.errors.length || document.warnings.length)
      throw new ConfigError(`invalid configuration file ${file}`)
    function checkNode(node: unknown): void {
      if (isAlias(node) || node && typeof node === "object" && ("tag" in node && !!node.tag || "anchor" in node && !!node.anchor)) throw new ConfigError(`invalid configuration file ${file}`)
      if (isMap(node)) {
        for (const item of node.items) {
          if (!isScalar(item.key) || typeof item.key.value !== "string")
            throw new ConfigError(`invalid configuration file ${file}`)
          checkNode(item.value)
        }
      } else if (isSeq(node)) for (const item of node.items) checkNode(item)
      else if (
        isScalar(node) &&
        (node.value === null || typeof node.value === "number")
      )
        throw new ConfigError(`invalid configuration file ${file}`)
    }
    if (document.contents) checkNode(document.contents)
    const value: unknown = document.toJS()
    if (value === null) return {}
    if (typeof value !== "object" || Array.isArray(value))
      throw new ConfigError(`invalid configuration file ${file}`)
    return value
  })
}
type VersionHolder = { read: () => unknown }
const stores = new Set<WeakRef<VersionHolder>>()
const OperationVersions = Context.Reference<ReadonlyMap<VersionHolder, unknown> | undefined>("groot/ConfigOperationVersions", { defaultValue: () => undefined })
/** Capture every live configuration store at an operation boundary. */
export function pinOperation<A, E, R>(effect: Effect.Effect<A, E, R>): Effect.Effect<A, E, R> {
  return Effect.suspend(() => {
    const versions = new Map<VersionHolder, unknown>()
    for (const reference of stores) {
      const holder = reference.deref()
      if (holder) versions.set(holder, holder.read())
      else stores.delete(reference)
    }
    return Effect.provideService(effect, OperationVersions, versions)
  })
}
/** Construct one immutable service; each read returns an atomic snapshot. */
export function make<F extends Fields>(
  schema: Group<F>,
  sources: Sources = {},
): Effect.Effect<ConfigStore<F>, ConfigError> {
  const load = Effect.flatMap(
    Effect.mapError(
      sources.external ?? Effect.succeed({}),
      () => new ConfigError("external configuration provider failed"),
    ),
    (external) =>
      Effect.try({
        try: () => {
          const names = new Set<string>(),
            envNames = new Set<string>()
          const declared = new Map(schema.definitions.map((d) => [d.key, d]))
          for (const d of schema.definitions) {
            if (d.when && !declared.has(d.when.key))
              throw new ConfigError(`${d.key}: unknown conditional key`)
            for (const name of [d.key, ...(d.aliases ?? [])]) {
              const raw = name.startsWith("GROOT_")
              const envName = raw
                ? name
                : `GROOT_${name.replaceAll("-", "_").replaceAll(".", "__").toUpperCase()}`
              if ((!raw && names.has(name)) || envNames.has(envName))
                throw new ConfigError(`${d.key}: duplicate configuration alias`)
              if (!raw) names.add(name)
              envNames.add(envName)
            }
          }
          const environment = sources.environment ?? ((sources.env ?? process.env).GROOT_ENV || "development")
          const layerSources = ["default.yaml", `${environment}.yaml`, ...(environment === "development" ? ["local.yaml"] : []), "external[1]"]
          const rawLayers = [...readFiles(sources), external]
          const allowed = new Set(
            schema.definitions.flatMap((d) => [
              d.key,
              ...(d.aliases ?? []).filter((a) => !a.startsWith("GROOT_")),
            ]),
          )
          const layers = rawLayers.map((layer) => {
            const result: Record<string, unknown> = Object.create(null)
            const flatten = (value: unknown, prefix = ""): void => {
              if (!value || typeof value !== "object" || Array.isArray(value))
                throw new ConfigError("invalid configuration object")
              for (const [key, child] of Object.entries(value)) {
                const full = prefix ? `${prefix}.${key}` : key
                if (child && typeof child === "object" && !Array.isArray(child))
                  flatten(child, full)
                else {
                  if (Object.hasOwn(result, full))
                    throw new ConfigError(
                      `${full}: duplicate configuration key`,
                    )
                  if (sources.strict && !allowed.has(full))
                    throw new ConfigError(`${full}: unknown configuration key`)
                  result[full] = child
                }
              }
            }
            flatten(layer)
            return result
          })
          const env = sources.env ?? process.env
          const raw = new Map<string, unknown>(), origins = new Map<string, string>(), fromYaml = new Map<string, boolean>()
          for (const d of schema.definitions) {
            let value: unknown = d.default, origin = d.default === undefined ? "" : "default", yaml = false
            for (const [layerIndex, layer] of layers.entries()) {
              const entries = [
                d.key,
                ...(d.aliases ?? []).filter((a) => !a.startsWith("GROOT_")),
              ]
                .map((key) => layer[key])
                .filter((v) => v !== undefined)
              if (entries.length > 1)
                throw new ConfigError(`${d.key}: conflicting aliases`)
              if (entries.length) { value = entries[0]; origin = layerSources[layerIndex]!; yaml = layerIndex < layers.length - 1 }
            }
            const envEntries = [d.key, ...(d.aliases ?? [])].map(key => key.startsWith("GROOT_") ? key : `GROOT_${key.replaceAll("-", "_").replaceAll(".", "__").toUpperCase()}`).filter(key => env[key] !== undefined)
            if (envEntries.length > 1) throw new ConfigError(`${d.key}: conflicting aliases`)
            if (envEntries.length) { origin = envEntries[0]!; value = env[origin]; yaml = false }
            if (yaml && (d.type === "int" || d.type === "int64") && typeof value !== "bigint") throw new ConfigError(`${d.key}: expected integer`)
            if (yaml && d.type === "bool" && typeof value !== "boolean") throw new ConfigError(`${d.key}: expected boolean`)
            origins.set(d.key, origin); fromYaml.set(d.key, yaml)
            raw.set(d.key, value)
          }
          const output: Record<string, unknown> = {}, reports = new Map<string, Explanation>()
          const entries = Object.entries(schema.fields)
          for (let i = 0; i < entries.length; i++) {
            const [name] = entries[i]!,
              d = schema.definitions[i]!
            const active =
              !d.when || String(raw.get(d.when.key)) === d.when.equals
            try {
              const value = convert(
                active ? d : { ...d, required: false },
                raw.get(d.key),
              )
              if (value !== undefined && entries[i]![1].validate) {
                let valid = false
                try {
                  valid = entries[i]![1].validate!(value)
                } catch {}
                if (!valid) throw new Error("invalid value")
              }
              output[name] = value
              reports.set(d.key, Object.freeze({ key: d.key, value: d.sensitive && value !== undefined ? "[REDACTED]" : value ?? null, present: value !== undefined, source: origins.get(d.key) ?? "", sensitive: !!d.sensitive }))
            } catch (e) {
              throw new ConfigError(
                `${d.key}: ${e instanceof Error ? e.message : "invalid value"}`,
              )
            }
          }
          Object.defineProperty(output, "toJSON", {
            enumerable: false,
            value: () =>
              Object.fromEntries(
                Object.entries(output).map(([key, value]) => [
                  key,
                  typeof value === "bigint" ? value.toString() : value,
                ]),
              ),
          })
          return { values: Object.freeze(output) as Values<F>, reports }
        },
        catch: (e) =>
          e instanceof ConfigError
            ? e
            : new ConfigError("unable to load configuration"),
      }),
  )
  return Effect.map(load, (initial) => {
    let current = initial
    const holder: VersionHolder = { read: () => current }
    stores.add(new WeakRef(holder))
    const mutex = Semaphore.makeUnsafe(1)
    const fieldKeys = Object.freeze(Object.fromEntries(Object.keys(schema.fields).map((name, i) => [name, schema.definitions[i]!.key])) as Record<keyof F, string>)
    const makeService = (get: () => typeof current, fixed = false): ConfigService<F> => Object.freeze({
      snapshot: Effect.map(OperationVersions, versions => ((!fixed ? versions?.get(holder) as typeof current | undefined : undefined) ?? get()).values),
      explain: (key: string) => Effect.map(OperationVersions, versions => ((!fixed ? versions?.get(holder) as typeof current | undefined : undefined) ?? get()).reports.get(key)),
      pin: Effect.map(OperationVersions, versions => { const version = (!fixed ? versions?.get(holder) as typeof current | undefined : undefined) ?? get(); return makeService(() => version, true) }),
      definitions: schema.definitions, fieldKeys,
    })
    return Object.freeze({
      service: makeService(() => current),
      reload: mutex.withPermit(
        Effect.flatMap(load, (next) =>
          Effect.try({
            try: () => {
              for (const [index, name] of Object.keys(
                schema.fields,
              ).entries()) {
                const d = schema.definitions[index]!
                const a = current.values[name],
                  b = next.values[name]
                const equal =
                  Redacted.isRedacted(a) && Redacted.isRedacted(b)
                    ? Redacted.value(a) === Redacted.value(b)
                    : a === b
                if (d.lifecycle === "startup" && !equal)
                  throw new ConfigError(
                    `${d.key}: startup setting cannot be reloaded`,
                  )
              }
              current = next
              return current.values
            },
            catch: (e) =>
              e instanceof ConfigError ? e : new ConfigError("reload failed"),
          }),
        ),
      ),
    })
  })
}
/** Bind a configuration service into Effect's native Context and Layer. */
export function layer<I, F extends Fields>(
  tag: Context.Key<I, ConfigService<F>>,
  schema: Group<F>,
  sources: Sources = {},
): Layer.Layer<I, ConfigError> {
  return Layer.effect(
    tag,
    Effect.map(make(schema, sources), (store) => store.service),
  )
}

/** Periodically refresh the store within the caller's scope, retaining the last valid snapshot on failure. */
export function watch<F extends Fields>(
  store: ConfigStore<F>,
  intervalMs: number,
  onError: (error: ConfigError) => void = () => { console.error("configuration reload failed; retaining the last valid snapshot") },
): Effect.Effect<void, never, Scope.Scope> {
  if (!Number.isFinite(intervalMs) || intervalMs <= 0)
    throw new Error("invalid watch interval")
  return Effect.asVoid(
    Effect.forkScoped(
      Effect.forever(
        Effect.andThen(Effect.sleep(intervalMs), Effect.catch(store.reload, () => Effect.sync(() => { try { onError(new ConfigError("configuration reload failed")) } catch {} }))),
      ),
    ),
  )
}

const selectorMetadata = new WeakMap<object, { validate: (group: Group<Fields>) => Effect.Effect<void, ConfigError, unknown> }>()
/** Verify the selected candidate's schema belongs to the already validated startup snapshot. */
export function validateCandidate(selection: unknown, group: unknown): Effect.Effect<void, ConfigError, unknown> {
  if (!group || typeof group !== "object" || !("definitions" in group) || !Array.isArray(group.definitions)) return Effect.fail(new ConfigError("invalid candidate configuration"))
  const metadata = selection && typeof selection === "object" ? selectorMetadata.get(selection) : undefined
  return metadata ? metadata.validate(group as Group<Fields>) : Effect.fail(new ConfigError("candidate configuration requires a Config.selector"))
}
/** Resolve a provider selector from immutable startup settings. */
export function selector<I, F extends Fields, K extends keyof F>(tag: Context.Key<I, ConfigService<F>>, field: K, key: string): Effect.Effect<Extract<Values<F>[K], string>, ConfigError, I> {
  const result = Effect.flatMap(tag, service => {
    const definition = service.definitions.find(d => d.key === key)
    if (service.fieldKeys[field] !== key || !definition || definition.type !== "provider" || definition.lifecycle !== "startup") return Effect.fail(new ConfigError(`${key}: invalid provider selector`))
    return Effect.flatMap(service.snapshot, snapshot => {
      const value = snapshot[field]
      return typeof value === "string" ? Effect.succeed(value as Extract<Values<F>[K], string>) : Effect.fail(new ConfigError(`${key}: provider selection is missing`))
    })
  })
  selectorMetadata.set(result, { validate: group => Effect.flatMap(tag, service => {
    for (const definition of group.definitions) {
      const actual = service.definitions.find(d => d.key === definition.key)
      if (!actual || JSON.stringify(actual) !== JSON.stringify(definition)) return Effect.fail(new ConfigError(`${definition.key}: candidate configuration not in startup schema`))
    }
    return Effect.void
  }) })
  return result

}

type Namespaced<P extends string, F extends Fields> = { readonly [K in keyof F as K extends string ? `${P}.${K}` : never]: F[K] }
/** Namespace field names while retaining their canonical configuration keys. */
export function namespace<const P extends string, F extends Fields>(prefix: P, group: Group<F>): Group<Namespaced<P, F>> {
  const fields = Object.fromEntries(Object.entries(group.fields).map(([name, key]) => [`${prefix}.${name}`, key]))
  return Object.freeze({ prefix: group.prefix, fields, definitions: group.definitions }) as unknown as Group<Namespaced<P, F>>
}
/** Project a shared immutable snapshot into one module's typed settings service. */
export function scope<F extends Fields>(service: ConfigService<Fields>, group: Group<F>, namespace?: string): ConfigService<F> {
  const fieldKeys = Object.freeze(Object.fromEntries(Object.keys(group.fields).map((name, i) => [name, group.definitions[i]!.key])) as Record<keyof F, string>)
  const snapshot = Effect.map(service.snapshot, value => Object.freeze(Object.fromEntries(Object.keys(group.fields).map(name => [name, value[namespace ? `${namespace}.${name}` : name]]))) as Values<F>)
  return Object.freeze({ snapshot, explain: (key: string) => group.definitions.some(d => d.key === key) ? service.explain(key) : Effect.succeed(undefined), pin: Effect.map(service.pin, pinned => scope(pinned, group, namespace)), definitions: group.definitions, fieldKeys })
}

/** A public startup string is either literal, a configuration key, or a concatenation. */
export type StartupString = string | { readonly config: string } | { readonly concat: readonly StartupString[] }
export function resolveStartupString(service: ConfigService<any>, expression: StartupString): Effect.Effect<string, ConfigError> {
  return Effect.gen(function* () {
    if (typeof expression === "string") return expression
    if (!expression || typeof expression !== "object" || Array.isArray(expression)) return yield* Effect.fail(new ConfigError("invalid startup string"))
    const keys = Object.keys(expression)
    if (keys.length !== 1) return yield* Effect.fail(new ConfigError("invalid startup string"))
    if ("config" in expression && typeof expression.config === "string") {
      const definition = service.definitions.find(d => d.key === expression.config)
      if (!definition || definition.type !== "string" || definition.lifecycle !== "startup" || definition.sensitive) return yield* Effect.fail(new ConfigError("startup string requires a public startup configuration key"))
      const report = yield* service.explain(expression.config)
      if (!report?.present || typeof report.value !== "string") return yield* Effect.fail(new ConfigError("startup string is unavailable"))
      return report.value
    }
    if ("concat" in expression && Array.isArray(expression.concat) && expression.concat.length) return (yield* Effect.all(expression.concat.map(part => resolveStartupString(service, part)))).join("")
    return yield* Effect.fail(new ConfigError("invalid startup string"))
  })
}
export function resolveTransportMetadata<T extends object>(service: ConfigService<any>, metadata: T & { readonly path?: StartupString; readonly toolName?: StartupString }): Effect.Effect<Omit<T, "path" | "toolName"> & { readonly path?: `/${string}`; readonly toolName?: string }, ConfigError> {
  return Effect.gen(function* () {
    const path = metadata.path === undefined ? undefined : yield* resolveStartupString(service, metadata.path)
    const toolName = metadata.toolName === undefined ? undefined : yield* resolveStartupString(service, metadata.toolName)
    if (path !== undefined && (["/healthz", "/readyz", "/openapi.json", "/docs", "/mcp"].some(prefix => path === prefix || path.startsWith(prefix + "/")) || path.length > 512 || !path.startsWith("/") || path.includes("//") || path.split("/").some(segment => segment === "." || segment === ".." || !/^[A-Za-z0-9._~-]*$/.test(segment)))) return yield* Effect.fail(new ConfigError("invalid HTTP path"))
    if (toolName !== undefined && !/^[A-Za-z0-9_.-]{1,128}$/.test(toolName)) return yield* Effect.fail(new ConfigError("invalid MCP tool name"))
    const { path: _path, toolName: _toolName, ...rest } = metadata
    return { ...rest, ...(path === undefined ? {} : { path: path as `/${string}` }), ...(toolName === undefined ? {} : { toolName }) }
  })
}
