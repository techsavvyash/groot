// Optional browser check against the local preview or a published docs origin.
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { devices, webkit } from "playwright"

const baseURL = process.argv[2] ?? "http://127.0.0.1:4317"
const browser = await webkit.launch()
try {
  const page = await browser.newPage({
    ...devices["iPhone 14 Pro"], baseURL, reducedMotion: "reduce",
    viewport: { width: 393, height: 676 },
  })
  page.setDefaultTimeout(10000)
  // Capture the copy buttons' payload without touching the system clipboard.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async value => { window.copiedText = value } },
    })
  })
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
    const entry = nav.locator(`a[href="/${slug}"]`)
    const folderRow = nav.locator("details").filter({ has: page.locator(`a[href="/${slug}"]`) })
    if (!await entry.isVisible()) await folderRow.locator("summary").tap()
    await entry.tap()
    await page.waitForURL("/" + slug)
    await nav.locator(`a[href="/${slug}"][aria-current]`).waitFor({ state: "attached" })
    assert.equal(loads, 2, "Only a change of revision should reload the document")
  }

  // Both quickstarts must work as ordinary chapter links, including after
  // navigating back into the directory with the Quartz router.
  await page.goto("/documentation")
  for (const language of ["go", "typescript"]) {
    const slug = "quickstart-" + language
    const link = page.locator('article > ul > li > a[data-slug="' + slug + '"]')
    const icon = await link.locator("svg.file-icon").boundingBox()
    assert(icon && icon.width <= 32 && icon.height <= 32)
    await link.tap()
    await page.waitForURL("/" + slug)
    await page.locator("article #set-a-price").waitFor()
    assert(await page.locator("article").getByText("USD 5.00", { exact: false }).count() > 0)
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth))
    const markdown = readFileSync(new URL("../docs/" + slug + ".md", import.meta.url), "utf8")
    const examples = [...markdown.matchAll(/^```[^\n]*\n([\s\S]*?)^```$/gm)].map(match => match[1].trimEnd())
    const copied = await page.locator("article pre .clipboard-button").evaluateAll(buttons =>
      buttons.map(button => {
        window.copiedText = null
        button.click()
        return window.copiedText?.trimEnd()
      }))
    assert.deepEqual(copied, examples, "The copy buttons must preserve the runnable " + language + " examples")
    await page.locator("a.docs-link").tap()
    await page.waitForURL("/documentation")
  }
  await page.locator(".search-button").tap()
  await page.locator(".search-bar").fill("Validation")
  await page.locator(".result-card#validation").tap()
  await page.waitForURL("/validation")
  await page.locator("article #trigger-a-field-error").waitFor()

  // Old inbound links keep the section even though /documentation now
  // opens the practical guides.
  const previousLoads = loads
  let resumeIndex
  const delayed = new Promise(resolve => { resumeIndex = resolve })
  await page.route("**/static/contentIndex.json", async route => {
    await delayed
    await route.continue()
  }, { times: 1 })
  await page.goto("/documentation#the-problem")
  await page.waitForURL("/design#the-problem")
  await page.locator("article #the-problem").waitFor()
  resumeIndex()
  assert.equal(loads, previousLoads + 1, "A bookmark must keep the same document and search request")
  await page.locator("article code.mermaid svg .node").filter({ hasText: "Previewer" }).first().waitFor()
  await page.locator(".search-layout .results-container").waitFor({ state: "attached" })
  await page.locator(".search-button").tap()
  await page.locator(".search-bar").fill("Validation")
  await page.locator(".result-card#validation").waitFor()
  assert.equal(await page.locator(".search-layout .results-container").count(), 1)
  await page.locator(".result-card#validation").tap()
  await page.waitForURL("/validation")
  await page.locator("article #trigger-a-field-error").waitFor()

  // A delayed or unavailable stylesheet must never turn an icon into a full row.
  await page.route("**/index.css*", route => route.abort())
  await page.goto("/architecture")
  const sizes = await nav.locator(".folder-icon, details[open] .file-icon").evaluateAll(icons =>
    icons.map(icon => icon.getBoundingClientRect().width))
  assert(sizes.length > 5 && sizes.every(width => width > 0 && width <= 24))
  assert.deepEqual(errors, [])
  console.log("Verified mobile explorer, quickstarts, search, bookmarks, revision changes and unstyled icon sizes")
} finally {
  await browser.close()
}
