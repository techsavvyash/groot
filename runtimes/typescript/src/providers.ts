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
    as<const P extends Ports>(...ports: P & Compatible<A, P>) {
      type Output = Context.Service.Identifier<P[number]>
      const layer = Layer.effectContext(
        Effect.map(acquire, (instance): Context.Context<Output> => {
          const [first, ...rest] = ports
          let context = Context.make(first, instance)
          for (const port of rest) context = Context.add(context, port, instance)
          return context
        })
      )
      return Object.freeze({ acquire, ports: Object.freeze(ports), layer })
    }
  }
}

type Entry = { readonly layer: Layer.Layer<never, unknown, unknown> }
type Provider = Entry & {
  readonly acquire: Effect.Effect<unknown, unknown, unknown>
  readonly ports: Ports
}
type Services = readonly [Provider, ...Provider[]]

/** List dependencies before their consumers. */
export function services<const S extends Services>(...providers: S) {
  return Object.freeze(providers)
}

// Mirror Layer.provideMerge. A later provider cannot satisfy an earlier
// provider's requirements. For widened arrays retain every requirement.
type Inputs<T extends readonly Entry[], Available = never> =
  T extends readonly [infer Head extends Entry, ...infer Tail extends Entry[]]
    ? Exclude<Layer.Services<Head["layer"]>, Available> |
      Inputs<Tail, Available | Layer.Success<Head["layer"]>>
    : Layer.Services<T[number]["layer"]>

type Composed<T extends readonly Entry[]> = Layer.Layer<
  Layer.Success<T[number]["layer"]>,
  Layer.Error<T[number]["layer"]>,
  Inputs<T>
>

function compose<T extends readonly [Entry, ...Entry[]]>(entries: T): Composed<T> {
  let result = entries[0].layer
  for (const next of entries.slice(1)) result = Layer.provideMerge(next.layer, result)
  // Iteration erases tuple positions. Inputs above tracks that same left-to-right fold.
  return result as Composed<T>
}

type Declaration = { readonly name: string; readonly services: Services }

function validate(modules: readonly Declaration[]) {
  const bindings = new Map<string, string>()
  const constructors = new Map<Provider["acquire"], string>()
  for (const { name, services } of modules) {
    if (!name.trim()) throw new Error("A Groot module requires a name")
    for (const { acquire, ports } of services) {
      const previous = constructors.get(acquire)
      if (previous) throw new Error(`Provider declared twice in ${previous} and ${name}`)
      constructors.set(acquire, name)
      for (const { key } of ports) {
        const owner = bindings.get(key)
        if (owner) throw new Error(`Ambiguous port ${key} in ${owner} and ${name}`)
        bindings.set(key, name)
      }
    }
  }
}

function defineModule<const D extends Declaration>(declaration: D) {
  validate([declaration])
  return Object.freeze({ ...declaration, layer: compose<D["services"]>(declaration.services) })
}

export { defineModule as module }

/** Compose modules once, then provide the resulting native layer to the application. */
export function layer<const M extends readonly [Declaration & Entry, ...(Declaration & Entry)[]]>(...modules: M) {
  validate(modules)
  return compose(modules)
}
