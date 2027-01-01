// Quartz copies these components next to quartz.layout.ts at build time.
import type { QuartzComponent, QuartzComponentProps } from "./quartz/components/types"
// @ts-ignore Quartz bundles .inline.ts for the browser.
import interactions from "./docs.inline"

const groups = [
  ["Get started", "documentation", "quickstart", "quickstart-go", "quickstart-typescript", "project-layout", "books-preview"],
  ["Essentials", "services", "domain", "ports", "modules", "providers", "configuration"],
  ["HTTP & MCP", "http", "controllers", "mcp", "validation", "errors", "openapi"],
  ["Storage", "adapters", "provider-switching", "migrations", "transactions", "outbox"],
  ["Hosting & access", "development", "middleware", "hosting", "heimdall", "telemetry"],
  ["Tools & delivery", "generation", "planning", "testing", "build", "queries"],
  ["Reference", "cli", "troubleshooting", "contracts", "compiler", "ir-v1", "ir-v2"],
  ["Design & research", "design", "architecture", "implementation", "wire-experience", "huma-experience", "mcp-experience", "framework", "wiring", "developer-api"],
]

function chapters({ allFiles, fileData }: QuartzComponentProps) {
  const titles = new Map(allFiles.map(file => [String(file.slug), file.frontmatter?.title]))
  return groups.flatMap(([section, ...slugs]) => slugs.map(slug => {
    const title = titles.get(slug)
    if (!title) throw new Error("Missing Groot chapter: " + slug)
    return { section, slug, name: title.replace(/^\w+ · /, ""), current: fileData.slug === slug }
  }))
}

export const Brand: QuartzComponent = ({ fileData }) => (
  <>
    {fileData.slug !== "404" && (
      <button type="button" id="docs-menu" aria-label="Open chapters" aria-controls="chapters" aria-expanded="false">
        <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
          <path d="M3 5h18M3 12h18M3 19h18" />
        </svg>
      </button>
    )}
    <a class="docs-brand" href="/" data-router-ignore aria-label="Groot home">
      <img src="/static/icon.png" alt="" width="44" height="44" />Groot
    </a>
    <a class="docs-link" href="/documentation">Docs</a>
  </>
)

// Keep the forest as the default even in browsers with a light OS theme.
// An explicit reading preference takes priority and also drives syntax highlighting.
Brand.beforeDOMLoaded = `
  let theme = "dark"
  try { if (localStorage.getItem("theme") === "light") theme = "light" } catch {}
  document.documentElement.setAttribute("saved-theme", theme)
`
Brand.afterDOMLoaded = interactions

export const Theme: QuartzComponent = () => (
  <button type="button" id="docs-theme" aria-label="Toggle light theme" title="Toggle light theme">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
      <g class="sun"><circle cx="12" cy="12" r="4" /><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5"/></g>
      <path class="moon" d="M20.7 14A9 9 0 0 1 10 3.3 9 9 0 1 0 20.7 14Z"/>
    </svg>
  </button>
)

export const Repo: QuartzComponent = () => (
  <a class="docs-repo" href="https://github.com/techsavvyash/groot" aria-label="Groot on GitHub">
    <i aria-hidden="true"/><span>GitHub</span>
  </a>
)

export const Skip: QuartzComponent = () => (
  <a class="docs-skip" href="#chapter" data-router-ignore>Skip to content</a>
)

function FileIcon({ name }: { name: string }) {
  return (
    <svg class="file-icon" width="18" height="18" viewBox="0 0 16 16" aria-hidden="true" shape-rendering="crispEdges">
      <use href={"/forest/explorer.svg#" + name} />
    </svg>
  )
}

export const Chapters: QuartzComponent = props => {
  const pages = chapters(props)
  // A legacy tab can upgrade on its next ordinary link. Let Quartz retire
  // in-flight diagram renders before leaving a chapter with Mermaid.
  const nativeLink = props.fileData.hasMermaidDiagram ? undefined : true
  return (
    <nav id="chapters" aria-label="Documentation">
      <div class="explorer-tools">
        <h2>Explorer</h2>
        <button type="button" class="toggle-folders" hidden aria-label="Collapse all folders" title="Collapse all folders">
          <svg width="18" height="18" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linecap="round" aria-hidden="true">
            <path d="M2 13V3q0-1 1-1h10" />
            <rect x="6" y="6" width="12" height="12" rx="1.5" />
            <path d="M9.5 12h5" /><path class="plus" d="M12 9.5v5" />
          </svg>
        </button>
        <button type="button" class="close-chapters" aria-label="Close chapters" title="Close chapters">
          <svg width="20" height="20" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" aria-hidden="true">
            <path d="M4.5 4.5l11 11M4.5 15.5l11-11" />
          </svg>
        </button>
      </div>
      <div class="file-tree">
        {groups.map(([section, first]) => {
          const files = pages.filter(page => page.section === section)
          return (
            <details class="chapter-folder" data-folder={first} open={files.some(file => file.current)}>
              <summary>
                <svg class="disclosure" width="14" height="14" viewBox="0 0 14 14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="m5 3 4 4-4 4" />
                </svg>
                <svg class="folder-icon" width="24" height="22" viewBox="0 0 20 18" aria-hidden="true" shape-rendering="crispEdges">
                  <use class="shut" href="/forest/explorer.svg#folder" />
                  <use class="opened" href="/forest/explorer.svg#folder-open" />
                </svg>
                {section}
              </summary>
              <div class="files">
                {files.map(file => (
                  <a href={"/" + file.slug} data-router-ignore={nativeLink} aria-current={file.current ? "page" : undefined}>
                    <FileIcon name={file.slug} />{file.name}
                  </a>
                ))}
              </div>
            </details>
          )
        })}
      </div>
    </nav>
  )
}

export const Trail: QuartzComponent = props => {
  const page = chapters(props).find(item => item.current)
  if (!page) return null
  return (
    <div id="chapter" tabIndex={-1}>
      <img src="/home/art/sprout.webp" width="26" height="25" alt="" />
      <a href="/documentation">Docs</a><span aria-hidden="true">/</span>{page.section}
      {props.fileData.toc?.some(item => item.depth > 0) && (
        <details class="jump">
          <summary aria-label="On this page">
            <svg aria-hidden="true" width="19" height="19" viewBox="0 0 20 20" stroke="currentColor" fill="none" stroke-width="1.75" stroke-linecap="round">
              <path d="M2 5h1m4 0h11M2 10h1m4 0h11M2 15h1m4 0h11" />
            </svg>
            <span>On this page</span>
          </summary>
          <Sections {...props} />
        </details>
      )}
    </div>
  )
}

export const Sections: QuartzComponent = ({ fileData }) => {
  const headings = fileData.toc?.filter(entry => entry.depth > 0) ?? []
  if (!headings.length) return null
  return (
    <nav class="sections" aria-label="On this page">
      <h2>On this page</h2>
      <div>
        {headings.map(({ slug, text, depth }) => <a class={depth > 1 ? "subhead" : ""} href={"#" + slug}>{text}</a>)}
      </div>
    </nav>
  )
}

export const Grove: QuartzComponent = ({ fileData }) => {
  const guardian = ["documentation", "quickstart", "architecture", "books-preview", "providers", "generation"].includes(String(fileData.slug))
  return (
    <button class={"grove " + (guardian ? "guardian" : "waterfall")} type="button" aria-label="Wake the fireflies" title="Wake the fireflies">
      <img class="grove-art" src={guardian ? "/home/art/guardian.webp" : "/home/art/waterfall.webp"} alt="" width="224" height="190" />
      {!guardian && <img class="peek" src="/static/icon.png" width="46" height="46" alt="" />}
      {[1, 2, 3, 4, 5].map(() => <i aria-hidden="true"/>)}
    </button>
  )
}

export const TurnPage: QuartzComponent = props => {
  if (props.fileData.slug === "404") return null
  const pages = chapters(props)
  const index = pages.findIndex(page => page.current)
  if (index < 0) return null
  return (
    <footer class="doc-footer">
      <nav aria-label="Adjacent chapters">
        {[pages[index - 1], pages[index + 1]].map((page, i) => page &&
          <a class={i ? "next" : "previous"} href={"/" + page.slug}>
            <span>{i ? "Next →" : "← Previous"}</span>{page.name}
          </a>)}
      </nav>
      <div class="credits">
        <a href="https://quartz.jzhao.xyz/">Built with Quartz</a>
        <a class="canopy" href="#chapter" data-router-ignore>Back to top <img src="/home/art/branch.webp" alt="" width="38" height="32" /></a>
      </div>
      <Grove {...props} />
    </footer>
  )
}
