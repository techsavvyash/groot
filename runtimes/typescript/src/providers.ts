import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"
import { validateCandidate } from "./config.ts"
import type { Policy, ScopedPolicy, Limits, ReadyCheck } from "./access.ts"
import type { CustomTransport } from "./transports.ts"
import type { HttpMiddleware } from "effect/http/HttpMiddleware"
import { corsSnapshot, routeLimitsSnapshot, type HttpCors } from "./http-options.ts"

type Port = Context.Key<unknown, unknown>
type Ports = readonly [Port, ...Port[]]
type Compatible<A, P extends Ports> = {
  [I in keyof P]: [A] extends [Context.Service.Shape<P[I]>] ? P[I] : never
}

/** Declare one lazy acquisition and expose the acquired object through every port. */
export function provide<A, E, R>(acquire: Effect.Effect<A, E, R>) {
  return {
    named<const N extends string>(name: N) {
      return Object.freeze({
        name,
        acquire,
        config: <C>(settings: C) => Object.freeze({ name, acquire, settings }),
      })
    },
    as<const P extends Ports>(...ports: P & Compatible<A, P>) {
      type Output = Context.Service.Identifier<P[number]>
      const layer = Layer.effectContext(
        Effect.map(acquire, (instance): Context.Context<Output> => {
          const [first, ...rest] = ports
          let context = Context.make(first, instance)
          for (const port of rest)
            context = Context.add(context, port, instance)
          return context
        }),
      )
      return Object.freeze({ acquire, ports: Object.freeze(ports), layer })
    },
  }
}

type Selection = readonly [symbol, string]
const SelectedFamilies = Context.Service<ReadonlyMap<symbol, string>>("@groot/SelectedFamilies")
type Entry = { readonly layer: Layer.Layer<never, unknown, unknown>; readonly rawLayer?: Layer.Layer<never, unknown, unknown>; readonly preflights?: readonly Effect.Effect<Selection, unknown, unknown>[] }
type Provider = Entry & {
  readonly acquire: Effect.Effect<unknown, unknown, unknown>
  readonly ports: Ports
  readonly familyToken?: symbol
}
type Services = readonly Provider[]

/** List dependencies before their consumers. */
export function services<const S extends Services>(...providers: S) {
  return Object.freeze(providers)
}

// Mirror Layer.provideMerge. A later provider cannot satisfy an earlier
// provider's requirements. For widened arrays retain every requirement.
type Inputs<
  T extends readonly Entry[],
  Available = never,
> = T extends readonly [infer Head extends Entry, ...infer Tail extends Entry[]]
  ? | Exclude<Layer.Services<Head["layer"]>, Available>
    | Inputs<Tail, Available | Layer.Success<Head["layer"]>>
  : Layer.Services<T[number]["layer"]>

type Composed<T extends readonly Entry[]> = Layer.Layer<
  Layer.Success<T[number]["layer"]>,
  Layer.Error<T[number]["layer"]>,
  Inputs<T>
>

function rawCompose<T extends readonly Entry[]>(entries: T): Layer.Layer<never, unknown, unknown> {
  if (!entries.length) return Layer.empty
  let result = entries[0]!.rawLayer ?? entries[0]!.layer
  for (const next of entries.slice(1)) result = Layer.provideMerge(next.rawLayer ?? next.layer, result)
  return result
}
function compose<T extends readonly Entry[]>(entries: T): Composed<T> {
  const raw = rawCompose(entries)
  const checks = entries.flatMap(entry => entry.preflights ?? [])
  const validated = checks.length ? Layer.unwrap(Effect.map(Effect.all(checks), values => Layer.provide(raw, Layer.succeed(SelectedFamilies, new Map(values))))) : raw
  return validated as Composed<T>
}

type Declaration = { readonly name: string; readonly services: Services }

function validate(modules: readonly Declaration[]) {
  const bindings = new Map<string, string>()
  const constructors = new Map<Provider["acquire"], string>()
  for (const { name, services } of modules) {
    if (!name.trim()) throw new Error("A Groot module requires a name")
    for (const { acquire, ports } of services) {
      const previous = constructors.get(acquire)
      if (previous)
        throw new Error(`Provider declared twice in ${previous} and ${name}`)
      constructors.set(acquire, name)
      for (const { key } of ports) {
        const owner = bindings.get(key)
        if (owner)
          throw new Error(`Ambiguous port ${key} in ${owner} and ${name}`)
        bindings.set(key, name)
      }
    }
  }
}

function defineModule<const D extends Declaration>(declaration: D) {
  validate([declaration])
  return Object.freeze({
    ...declaration,
    preflights: declaration.services.flatMap(service => service.preflights ?? []),
    rawLayer: rawCompose(declaration.services),
    layer: compose<D["services"]>(declaration.services),
  })
}

export { defineModule as module }

/** Compose modules once, then provide the resulting native layer to the application. */
export function layer<
  const M extends readonly [Declaration & Entry, ...(Declaration & Entry)[]],
>(...modules: M) {
  validate(modules)
  return compose(modules)
}

/** Select one startup-only implementation and publish the same instance to each port. */
export function family(name: string) {
  if (!name.trim()) throw new Error("A Groot family requires a name")
  return {
    as<const P extends Ports>(...ports: P) {
      return {
        providers<const C extends readonly [Candidate, ...Candidate[]]>(
          ...candidates: C & CompatibleCandidates<P, C>
        ) {
          const names = new Set<string>()
          for (const candidate of candidates) {
            if (!candidate.name.trim() || names.has(candidate.name))
              throw new Error(`Duplicate or empty provider in family ${name}`)
            names.add(candidate.name)
          }
          return {
            select<const S extends C[number]["name"] | Effect.Effect<C[number]["name"], unknown, unknown>>(selection: S) {
              if (typeof selection === "string" && !candidates.some(candidate => candidate.name === selection)) throw new Error(`Unknown provider for family ${name}`)
              const selected = (typeof selection === "string" ? Effect.succeed(selection) : selection) as Effect.Effect<C[number]["name"], unknown, unknown>
              const token: symbol = Symbol(name)
              const preflight: Effect.Effect<Selection, unknown, unknown> = Effect.flatMap(selected, value => {
                const candidate = candidates.find(candidate => candidate.name === value)
                if (!candidate) return Effect.fail(new Error(`Unknown provider for family ${name}`))
                return candidate.settings === undefined ? Effect.succeed([token, value] as const) : Effect.as(validateCandidate(selection, candidate.settings), [token, value] as const)
              })
              const acquire = Effect.flatMap(SelectedFamilies, choices => candidates.find(candidate => candidate.name === choices.get(token))!.acquire) as Effect.Effect<Effect.Success<C[number]["acquire"]>, Effect.Error<C[number]["acquire"]> | SelectionError<S>, Effect.Services<C[number]["acquire"]> | SelectionServices<S>>
              type Output = Context.Service.Identifier<P[number]>
              const layer = Layer.effectContext(
                Effect.map(acquire, (instance) => {
                  const [first, ...rest] = ports
                  let context = Context.make(first, instance)
                  for (const port of rest)
                    context = Context.add(context, port, instance)
                  return context as Context.Context<Output>
                }),
              )
              const entry = { layer, preflights: [preflight] }
              return Object.freeze({ acquire, familyToken: token, preflights: [preflight], ports: Object.freeze(ports), rawLayer: layer, layer: compose([entry] as const) })
            },
          }
        },
      }
    },
  }
}
type Candidate = {
  readonly name: string
  readonly acquire: Effect.Effect<unknown, unknown, unknown>
  readonly settings?: unknown
}
type CompatibleCandidates<P extends Ports, C extends readonly Candidate[]> = {
  [I in keyof C]: P extends Compatible<Effect.Success<C[I]["acquire"]>, P>
    ? C[I]
    : never
}

type SelectionError<S> = S extends Effect.Effect<unknown, infer E, unknown> ? E | Error : never
type SelectionServices<S> = S extends Effect.Effect<unknown, unknown, infer R> ? R : never

type Reachable<T extends readonly Entry[]> = Layer.Layer<
  Layer.Success<T[number]["layer"]>,
  Layer.Error<T[number]["layer"]> | Error,
  Exclude<Layer.Services<T[number]["layer"]>, Layer.Success<T[number]["layer"]>>
>

/** Build only providers reachable from enabled transport ports and their declared dependencies. */
export function reachable<const M extends readonly [Declaration & Entry, ...(Declaration & Entry)[]]>(
  modules: M, roots: readonly Port[],
  dependencies: readonly { readonly provider: Port; readonly candidate?: string; readonly requires: readonly Port[] }[],
): Reachable<M> {
  validate(modules)
  const owner = new Map<string, Provider>()
  for (const module of modules)
    for (const service of module.services)
      for (const port of service.ports) owner.set(port.key, service)

  return Layer.unwrap(Effect.gen(function* () {
    const ordered: Provider[] = []
    const active = new Set<Provider>()
    const visited = new Set<Provider>()
    const choices = new Map<symbol, string>()
    const visit = Effect.fnUntraced(function* (port: Port): Effect.fn.Return<void, unknown, unknown> {
      const service = owner.get(port.key)
      if (!service) return yield* Effect.fail(new Error(`No provider for reachable port ${port.key}`))
      if (active.has(service)) return yield* Effect.fail(new Error(`Cyclic provider dependency at ${port.key}`))
      if (visited.has(service)) return
      active.add(service)
      for (const preflight of service.preflights ?? []) {
        const [token, value] = yield* preflight
        choices.set(token, value)
      }
      const candidate = service.familyToken === undefined ? undefined : choices.get(service.familyToken)
      for (const rule of dependencies) {
        if (rule.candidate !== candidate || !service.ports.some(p => p.key === rule.provider.key)) continue
        for (const required of rule.requires) yield* visit(required)
      }
      active.delete(service)
      visited.add(service)
      ordered.push(service)
    })
    for (const root of roots) yield* visit(root)
    return Layer.provide(rawCompose(ordered), Layer.succeed(SelectedFamilies, choices))
  })) as Reachable<M>
}

/** Explicit application and transport declarations for the native bootstrap. */
export type Transport = { readonly kind: "http" | "mcp" } | CustomTransport
export function transports(...entries: readonly Transport[]) {
  if (new Set(entries.map(entry => entry.kind)).size !== entries.length) throw new Error("Duplicate transport declaration")
  return Object.freeze({ http: entries.some(entry => entry.kind === "http"), mcp: entries.some(entry => entry.kind === "mcp"), custom: Object.freeze(entries.filter((entry): entry is CustomTransport => entry.kind !== "http" && entry.kind !== "mcp")) })
}
export function application<
  const M extends readonly (Declaration & Entry)[],
  A extends Policy | ScopedPolicy = Policy,
>(declaration: {
  readonly name: string
  readonly modules: M
  readonly transports: ReturnType<typeof transports>
  readonly access?: A | undefined
  readonly limits?: Limits | undefined
  readonly readiness?: readonly ReadyCheck[] | undefined
  readonly telemetry?: Layer.Layer<any, never, never> | undefined
  readonly httpMiddleware?: readonly HttpMiddleware[] | undefined
  readonly cors?: HttpCors | undefined
}) {
  if (!declaration.name.trim()) throw new Error("An application requires a name")
  validate(declaration.modules)
  if (declaration.httpMiddleware !== undefined && (!Array.isArray(declaration.httpMiddleware) || declaration.httpMiddleware.some(middleware => typeof middleware !== "function"))) throw new Error("invalid HTTP middleware")
  const httpMiddleware = declaration.httpMiddleware === undefined ? undefined : Object.freeze([...declaration.httpMiddleware])
  const corsValue = declaration.cors
  if (corsValue !== undefined) corsSnapshot(corsValue, process.env.GROOT_ENV === "production")
  const cors: HttpCors | undefined = corsValue === undefined ? undefined : Object.freeze({
    ...corsValue,
    allowedOrigins: Object.freeze([...corsValue.allowedOrigins]),
    ...(corsValue.allowedMethods === undefined ? {} : { allowedMethods: Object.freeze([...corsValue.allowedMethods]) }),
    ...(corsValue.allowedHeaders === undefined ? {} : { allowedHeaders: Object.freeze([...corsValue.allowedHeaders]) }),
    ...(corsValue.exposedHeaders === undefined ? {} : { exposedHeaders: Object.freeze([...corsValue.exposedHeaders]) }),
  })
  const limits = declaration.limits === undefined ? undefined : Object.freeze({
    ...declaration.limits,
    ...(declaration.limits.httpRoutes === undefined ? {} : { httpRoutes: routeLimitsSnapshot(declaration.limits.httpRoutes) }),
  })
  return Object.freeze({ ...declaration, access: declaration.access, limits, readiness: declaration.readiness, telemetry: declaration.telemetry, httpMiddleware, cors, modules: Object.freeze([...declaration.modules]) as unknown as M })
}
