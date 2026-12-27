export interface Totals {
  readonly subtotal: number
  readonly discount: number
  readonly total: number
}

/** Price one line in paise using bounded safe integers. */
export function price(quantity: number, unitPaise: number): Totals | undefined {
  if (
    !Number.isSafeInteger(quantity) ||
    quantity < 1 ||
    quantity > 100_000 ||
    !Number.isSafeInteger(unitPaise) ||
    unitPaise < 1 ||
    unitPaise > 1_000_000_000
  )
    return undefined
  const subtotal = quantity * unitPaise
  const discount = quantity >= 10 ? Math.floor(subtotal / 20) : 0
  return { subtotal, discount, total: subtotal - discount }
}
