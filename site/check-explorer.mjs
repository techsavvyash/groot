// Optional browser check against the local preview or a published docs origin.
import assert from "node:assert/strict"
import { devices, webkit } from "playwright"

const baseURL = process.argv[2] ?? "http://127.0.0.1:4317"
const browser = await webkit.launch()
try {
  const page = await browser.newPage({
    ...devices["iPhone 14 Pro"], baseURL, reducedMotion: "reduce",
    viewport: { width: 393, height: 676 },
  })
  page.setDefaultTimeout(10000)
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  const nav = page.locator("#chapters")
  const active = nav.locator('a[aria-current="page"]')

  // Serve just the first chapter as an earlier deployment. The next tap must
  // replace the document once, then subsequent chapters should reuse it.
  await page.route("**/architecture", async route => {
    const response = await route.fetch()
    const body = (await response.text()).replaceAll(/\?v=[a-f0-9]{16}/g, "?v=previous")
    await route.fulfill({ response, body })
  }, { times: 1 })
  let loads = 0
  page.on("request", request => {
    if (request.resourceType() === "document") loads++
  })
  // Hold the diagram import until the first chapter navigation cancels it.
  const mermaid = "**/static/mermaid.esm.min.mjs"
  await page.route(mermaid, () => {}, { times: 1 })
  const downloading = page.waitForRequest(mermaid)
  await page.goto("/architecture", { waitUntil: "domcontentloaded" })
  await downloading
  for (const slug of ["hosting", "providers"]) {
    await page.locator("#docs-menu").tap()
    await active.waitFor()
    assert.equal(await nav.locator("summary").first().evaluate(el => getComputedStyle(el).display), "flex")
    const folder = await nav.locator(".folder-icon").first().boundingBox()
    const icon = await active.locator(".file-icon").boundingBox()
    assert.deepEqual([folder.width, folder.height, icon.width, icon.height], [26, 24, 20, 20])
    await nav.locator(`a[href="/${slug}"]`).tap()
    await page.waitForURL("/" + slug)
    await nav.locator(`a[href="/${slug}"][aria-current]`).waitFor({ state: "attached" })
    assert.equal(loads, 2, "Only a change of revision should reload the document")
  }

  // A delayed or unavailable stylesheet must never turn an icon into a full row.
  await page.route("**/index.css*", route => route.abort())
  await page.goto("/architecture")
  const sizes = await nav.locator(".folder-icon, details[open] .file-icon").evaluateAll(icons =>
    icons.map(icon => icon.getBoundingClientRect().width))
  assert(sizes.length > 5 && sizes.every(width => width > 0 && width <= 24))
  assert.deepEqual(errors, [])
  console.log("Verified phone explorer, version changes, chapter navigation and unstyled icon sizes")
} finally {
  await browser.close()
}
