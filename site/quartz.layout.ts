import { PageLayout, SharedLayout } from "./quartz/cfg"
import * as Component from "./quartz/components"

// Keep in-guide navigation fast, but let the browser load the standalone
// homepage. Search results can add new home links after the initial render.
const head = Component.Head()
head.afterDOMLoaded = `
  document.addEventListener("click", (event) => {
    const link = event.target.closest?.("a[href]")
    if (link?.origin === location.origin && ["/", "/index", "/index.html"].includes(link.pathname)) {
      link.dataset.routerIgnore = ""
    }
  }, true)
`

// components shared across all pages
export const sharedPageComponents: SharedLayout = {
  head,
  header: [],
  afterBody: [],
  footer: Component.Footer(),
}

// components for pages that display a single page (e.g. a single note)
export const defaultContentPageLayout: PageLayout = {
  beforeBody: [],
  left: [
    Component.PageTitle(),
    Component.MobileOnly(Component.Spacer()),
    Component.Flex({
      components: [
        {
          Component: Component.Search(),
          grow: true,
        },
        { Component: Component.Darkmode() },
        { Component: Component.ReaderMode() },
      ],
    }),
    Component.Explorer({ title: "Design chapters" }),
  ],
  right: [
    Component.DesktopOnly(Component.TableOfContents()),
  ],
}

// components for pages that display lists of pages  (e.g. tags or folders)
export const defaultListPageLayout: PageLayout = {
  beforeBody: [Component.Breadcrumbs(), Component.ArticleTitle(), Component.ContentMeta()],
  left: [
    Component.PageTitle(),
    Component.MobileOnly(Component.Spacer()),
    Component.Flex({
      components: [
        {
          Component: Component.Search(),
          grow: true,
        },
        { Component: Component.Darkmode() },
      ],
    }),
    Component.Explorer({ title: "Design chapters" }),
  ],
  right: [],
}
