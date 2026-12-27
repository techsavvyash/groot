import { PageLayout, SharedLayout } from "./quartz/cfg"
import * as Component from "./quartz/components"
import { Brand, Chapters, Grove, Repo, Sections, Skip, Theme, Trail, TurnPage } from "./docs-shell"

export const sharedPageComponents: SharedLayout = {
  head: Component.Head(),
  header: [Brand, Component.Search(), Component.ReaderMode(), Theme, Repo],
  afterBody: [],
  footer: TurnPage,
}

export const defaultContentPageLayout: PageLayout = {
  beforeBody: [Trail],
  left: [Skip, Chapters],
  right: [Sections, Grove],
}

export const defaultListPageLayout: PageLayout = {
  beforeBody: [Component.Breadcrumbs(), Component.ArticleTitle()],
  left: [Chapters],
  right: [],
}
