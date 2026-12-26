import * as Context from "effect/Context"
import * as Effect from "effect/Effect"
import * as Layer from "effect/Layer"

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

type Entry = { readonly layer: Layer.Layer<never, unknown, unknown>; readonly preflight?: Effect.Effect<unknown, unknown, unknown> }
type Provider = Entry & {
  readonly acquire: Effect.Effect<unknown, unknown, unknown>
  readonly ports: Ports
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

function compose<T extends readonly Entry[]>(
  entries: T,
): Composed<T> {
  if (!entries.length) return Layer.empty as unknown as Composed<T>
  let result = entries[0]!.layer
  for (const next of entries.slice(1))
    result = Layer.provideMerge(next.layer, result)
  // Validate every selector before opening any resource in the graph.
  const checks = entries.flatMap(entry => entry.preflight ? [entry.preflight] : [])
  const validated = checks.length ? Layer.unwrap(Effect.as(Effect.all(checks), result)) : result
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
    preflight: Effect.all(declaration.services.flatMap(service => service.preflight ? [service.preflight] : [])),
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
              const preflight = Effect.flatMap(selected, value => candidates.some(candidate => candidate.name === value) ? Effect.succeed(value) : Effect.fail(new Error(`Unknown provider for family ${name}`)))
              const acquire = Effect.flatMap(preflight, value => candidates.find(candidate => candidate.name === value)!.acquire) as Effect.Effect<Effect.Success<C[number]["acquire"]>, Effect.Error<C[number]["acquire"]> | SelectionError<S>, Effect.Services<C[number]["acquire"]> | SelectionServices<S>>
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
              return Object.freeze({
                acquire,
                preflight,
                ports: Object.freeze(ports),
                layer,
              })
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
}
type CompatibleCandidates<P extends Ports, C extends readonly Candidate[]> = {
  [I in keyof C]: P extends Compatible<Effect.Success<C[I]["acquire"]>, P>
    ? C[I]
    : never
}

type SelectionError<S> = S extends Effect.Effect<unknown, infer E, unknown> ? E | Error : never
type SelectionServices<S> = S extends Effect.Effect<unknown, unknown, infer R> ? R : never
