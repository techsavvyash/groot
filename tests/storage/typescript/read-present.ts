import type { ReadOutcome } from "./read.ts"

/** Format one authorized page without further I/O or policy checks. */
export function presentInventory(outcome: ReadOutcome) {
  if (outcome.outcome !== "ok") return { outcome: outcome.outcome }
  const { outcome: status, mode, facts } = outcome
  return {
    outcome: status, mode,
    data: facts,
    screen: facts.map(({ sku, available, version, actions }) => ({
      label: `${sku} · ${available} available`, version, reserve: actions.includes("reserve"),
    })),
    tool: facts.map(({ sku, available, version, actions }) => ({
      sku, available, version, reserve: actions.includes("reserve"),
    })),
  }
}
