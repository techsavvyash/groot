// Accept JavaScript's finite numeric value without letting a decimal fraction
// masquerade as an integer after IEEE-754 rounding or underflow.
export function portableNumberLiteral(token: string): number | undefined {
  const text = token.replaceAll("_", "")
  const value = Number(text)
  if (!Number.isFinite(value)) return
  if (/^0(?:[xob])/i.test(text)) return Number.isSafeInteger(value) ? value : undefined
  // Legacy octal forms are not valid numeric tokens in an ESM application.
  if (/^0\d/.test(text)) return
  if (!Number.isInteger(value)) return value
  if (!Number.isSafeInteger(value)) return

  const parts = /^(\d*)(?:\.(\d*))?(?:e([+-]?\d+))?$/i.exec(text)
  if (!parts) return
  const fraction = parts[2] ?? ""
  const digits = parts[1] + fraction
  let lastNonzero = digits.length
  while (lastNonzero && digits[lastNonzero - 1] === "0") lastNonzero--
  if (lastNonzero === 0 || fraction.length - Number(parts[3] ?? 0) <= digits.length - lastNonzero)
    return value
}
