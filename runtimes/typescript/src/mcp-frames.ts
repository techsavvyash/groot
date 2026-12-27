import { Effect, Stream } from "effect"

/** Bound each buffered NDJSON frame; pass oversized and invalid UTF-8 through. */
export function guardMcpFrames<E, R>(input: Stream.Stream<Uint8Array, E, R>, limit: number, guard: (text: string) => string): Stream.Stream<Uint8Array, E, R> {
  return Stream.suspend(() => {
    let pending: number[] = []
    let oversized = false
    const decoder = new TextDecoder("utf-8", { fatal: true })
    const encoder = new TextEncoder()
    const update = (bytes: Uint8Array): Uint8Array => {
      const output: number[] = []
      for (const byte of bytes) {
        if (oversized) {
          output.push(byte)
          if (byte === 10) oversized = false
          continue
        }
        pending.push(byte)
        if (pending.length - (byte === 10 ? 1 : 0) > limit) {
          for (const value of pending) output.push(value)
          pending = []
          oversized = byte !== 10
        } else if (byte === 10) {
          const raw = Uint8Array.from(pending)
          pending = []
          const cr = raw.length > 1 && raw[raw.length - 2] === 13
          try {
            const text = decoder.decode(raw.subarray(0, raw.length - (cr ? 2 : 1)))
            const guarded = guard(text)
            if (guarded === text) for (const value of raw) output.push(value)
            else {
              for (const value of encoder.encode(guarded)) output.push(value)
              if (cr) output.push(13)
              output.push(10)
            }
          } catch {
            for (const value of raw) output.push(value)
          }
        }
      }
      return Uint8Array.from(output)
    }
    return Stream.concat(Stream.map(input, update), Stream.fromEffect(Effect.sync(() => Uint8Array.from(pending))))
  })
}
