// The root is a standalone document, including links created later by search.
document.addEventListener("click", event => {
  const link = (event.target as Element).closest<HTMLAnchorElement>("a[href]")
  if (link?.origin === location.origin && ["/", "/index", "/index.html"].includes(link.pathname)) {
    link.dataset.routerIgnore = ""
  }
}, true)

// On Back/Forward the browser can try to restore the fragment while Quartz
// is still showing the previous chapter. Wait for the new DOM.
let historyTarget = ""
window.addEventListener("popstate", () => {
  historyTarget = location.hash ? location.href : ""
})

// Keep native disclosure semantics and ordinary links. Arrow keys are an
// additional way to navigate the visible rows, independent of Tab order.
function setupExplorer(nav: HTMLElement, signal: AbortSignal) {
  const tree = nav.querySelector<HTMLElement>(".file-tree")!
  const toggle = nav.querySelector<HTMLButtonElement>(".toggle-folders")!
  const folders = Array.from(tree.querySelectorAll<HTMLDetailsElement>("details"))
  const storageKey = "groot.docs.folders"
  let saved: string[] = []
  try {
    const value = JSON.parse(sessionStorage.getItem(storageKey) ?? "[]")
    if (Array.isArray(value)) saved = value
  } catch {}

  for (const folder of folders) {
    folder.open = !!folder.querySelector("[aria-current]") || saved.includes(folder.dataset.folder!)
  }

  let expanded = folders.filter(folder => folder.open)
  function updateTools() {
    const collapsed = expanded.length === 0
    toggle.classList.toggle("expand", collapsed)
    toggle.title = collapsed ? "Expand all folders" : "Collapse all folders"
    toggle.setAttribute("aria-label", toggle.title)
  }
  function rememberFolders() {
    expanded = folders.filter(folder => folder.open)
    const slugs = expanded.map(folder => folder.dataset.folder)
    try { sessionStorage.setItem(storageKey, JSON.stringify(slugs)) } catch {}
    updateTools()
  }
  for (const folder of folders) {
    folder.addEventListener("toggle", () => {
      // Ignore events queued by restoring the tree or opening all folders.
      if (expanded.includes(folder) === folder.open) return
      if (folder.open) reveal(folder.querySelector("a")!)
      rememberFolders()
    }, { signal })
  }
  updateTools()
  toggle.addEventListener("click", () => {
    const expand = folders.every(folder => !folder.open)
    for (const folder of folders) folder.open = expand
    rememberFolders()
  }, { signal })
  // Tabs still running the pre-explorer script get native folders and links.
  // Let Quartz take over only once the matching controls are connected.
  toggle.hidden = false
  tree.querySelectorAll("a[data-router-ignore]").forEach(link => link.removeAttribute("data-router-ignore"))

  function reveal(item: HTMLElement) {
    if (!tree.clientHeight) return
    const y = item.getBoundingClientRect().top - tree.getBoundingClientRect().top
    const overflow = y + item.offsetHeight - tree.clientHeight
    if (y < 0) tree.scrollTop += y - 8
    else if (overflow > 0) tree.scrollTop += overflow + 8
  }
  tree.addEventListener("keydown", event => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return
    const item = event.target as HTMLElement
    const folder = item.closest("details")
    if (!folder) return
    const rows = Array.from(tree.querySelectorAll<HTMLElement>("summary, details[open] a"))
    const index = rows.indexOf(item)
    if (index < 0) return
    let next: HTMLElement | undefined
    switch (event.key) {
      case "ArrowDown": next = rows[index + 1]; break
      case "ArrowUp": next = rows[index - 1]; break
      case "Home": next = rows[0]; break
      case "End": next = rows[rows.length - 1]; break
      case "ArrowRight":
        if (item.matches("summary")) {
          if (folder.open) next = rows[index + 1]
          else folder.open = true
        }
        break
      case "ArrowLeft":
        if (item.matches("summary")) folder.open = false
        else next = folder.querySelector("summary")!
        break
      default: return
    }
    event.preventDefault()
    if (next) {
      next.focus({ preventScroll: true })
      reveal(next)
    }
  }, { signal })

  // Only scroll the tree. Calling scrollIntoView here would move the article.
  return (focus = false) => {
    const current = tree.querySelector<HTMLElement>('[aria-current="page"]')
    const folder = current?.closest("details")
    const target = folder?.open ? current : folder?.querySelector("summary")
    if (!target) return
    reveal(target)
    if (focus) target.focus({ preventScroll: true })
  }
}

document.addEventListener("nav", () => {
  // Keep incoming links to the original architecture chapter working.
  if (location.pathname === "/documentation" && [
    "#groot-system-design", "#find-a-design-decision", "#the-problem", "#one-request-through-the-system",
    "#decisions-and-trade-offs", "#reading-order", "#what-has-been-exercised",
  ].includes(location.hash)) {
    // Use Quartz's history navigation so the in-flight search index survives
    // the redirect and Back skips the obsolete URL. Let the current router
    // finish the nav event before asking it to load the replacement article.
    const original = location.href
    const target = new URL(original)
    target.pathname = "/design"
    requestAnimationFrame(() => {
      if (location.href !== original) return
      history.replaceState(history.state, "", target)
      historyTarget = target.href
      window.spaNavigate(target, true)
    })
    return
  }
  const menu = document.querySelector<HTMLButtonElement>("#docs-menu")
  const chapters = document.querySelector<HTMLElement>("#chapters")
  const theme = document.querySelector<HTMLButtonElement>("#docs-theme")
  if (!theme) return

  const controller = new AbortController()
  const { signal } = controller
  const root = document.documentElement
  window.addCleanup(() => controller.abort())
  // Offer line breaks at path separators without modifying the command
  // string read by Quartz's copy button.
  for (const token of document.querySelectorAll('pre[data-language="sh"] [data-line] > span')) {
    if (token.childElementCount || !token.textContent?.includes("/")) continue
    const parts = token.textContent.split(/(?<![:/])\/(?!\/)/)
    if (parts.length < 2) continue
    token.replaceChildren(parts[0])
    for (const part of parts.slice(1)) token.append("/", document.createElement("wbr"), part)
  }
  // Reuse the same tiny chapter icons in the feature directory. Each
  // entry stays a normal Markdown link, usable even without scripting.
  if (chapters && document.body.dataset.slug === "documentation") {
    for (const entry of document.querySelectorAll<HTMLAnchorElement>("article > ul > li > a[data-slug]")) {
      if (entry.querySelector("svg")) continue
      const icon = chapters.querySelector('a[href="/' + entry.dataset.slug + '"] svg.file-icon')
      if (icon) entry.prepend(icon.cloneNode(true))
    }
  }
  const search = document.querySelector(".search-button")
  search?.setAttribute("aria-label", "Search documentation")
  search?.setAttribute("data-key", /Mac|iPad|iPhone/.test(navigator.platform) ? "⌘ K" : "Ctrl K")
  const reader = document.querySelector(".readermode")
  reader?.setAttribute("aria-label", "Reader mode")
  reader?.setAttribute("title", "Reader mode")
  const syncReader = () => reader?.setAttribute("aria-pressed", String(root.getAttribute("reader-mode") === "on"))
  syncReader()
  document.addEventListener("readermodechange", syncReader, { signal })
  theme.setAttribute("aria-pressed", String(root.getAttribute("saved-theme") === "light"))
  theme.addEventListener("click", () => {
    const next = root.getAttribute("saved-theme") === "light" ? "dark" : "light"
    root.setAttribute("saved-theme", next)
    theme.setAttribute("aria-pressed", String(next === "light"))
    try { localStorage.setItem("theme", next) } catch {}
    document.dispatchEvent(new CustomEvent("themechange", { detail: { theme: next } }))
  }, { signal })

  if (!menu || !chapters) return
  const drawer = window.matchMedia("(max-width: 850px)")
  const isOpen = () => menu.getAttribute("aria-expanded") === "true"
  const revealChapter = setupExplorer(chapters, signal)
  const jump = document.querySelector<HTMLDetailsElement>(".jump")

  function setMenu(open: boolean, restoreFocus = true) {
    menu!.setAttribute("aria-expanded", String(open))
    menu!.setAttribute("aria-label", open ? "Close chapters" : "Open chapters")
    document.body.classList.toggle("show-chapters", open)
    if (open) {
      revealChapter(true)
    } else if (restoreFocus) menu!.focus({ preventScroll: true })
  }
  revealChapter()
  menu.addEventListener("click", () => setMenu(!isOpen()), { signal })
  drawer.addEventListener("change", () => {
    setMenu(false, false)
    revealChapter()
  }, { signal })
  document.addEventListener("click", event => {
    const target = event.target as Element
    if (jump?.open && !target.closest(".jump summary")) jump.open = false
    if (!isOpen()) return
    if (target.closest("#docs-menu")) return
    if (target.closest(".close-chapters")) setMenu(false)
    else if (target.closest("a") || !chapters.contains(target)) setMenu(false, false)
  }, { signal })
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && jump?.open) {
      event.preventDefault()
      event.stopImmediatePropagation()
      jump.open = false
      jump.querySelector("summary")?.focus()
      return
    }
    if (!isOpen()) return
    if (event.key === "Escape") {
      event.preventDefault()
      event.stopImmediatePropagation()
      setMenu(false)
    }
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") setMenu(false, false)
    if (event.key !== "Tab") return
    const items = chapters.querySelectorAll<HTMLElement>("button, summary, details[open] a")
    const first = items[0], last = items[items.length - 1]
    if (document.activeElement === (event.shiftKey ? first : last)) {
      event.preventDefault()
      ;(event.shiftKey ? last : first)?.focus()
    }
  }, { signal, capture: true })

  // Keep the in-page index in step with long chapters and deep links.
  const entries = Array.from(document.querySelectorAll<HTMLAnchorElement>(".sidebar.right .sections a"), link => ({
    link, heading: document.getElementById(decodeURIComponent(link.hash.slice(1))),
  }))
  let selected: HTMLAnchorElement | undefined
  let frame = 0
  function trackReading() {
    frame = 0
    const rail = entries[0]?.link.parentElement
    if (!rail?.clientHeight) return
    let current = entries[0].link
    for (const { link, heading } of entries) {
      if (heading && heading.getBoundingClientRect().top <= 135) current = link
    }
    if (window.scrollY + innerHeight >= root.scrollHeight - 4) current = entries[entries.length - 1].link
    if (current === selected) return
    selected?.removeAttribute("aria-current")
    current.setAttribute("aria-current", "location")
    selected = current
    const y = current.getBoundingClientRect().top - rail.getBoundingClientRect().top
    if (y < 0 || y + current.offsetHeight > rail.clientHeight) rail.scrollTop += y - rail.clientHeight / 3
  }
  const schedule = () => { if (!frame) frame = requestAnimationFrame(trackReading) }
  const restoreAnchor = historyTarget === location.href
  historyTarget = ""
  frame = requestAnimationFrame(() => {
    if (restoreAnchor) {
      let id = location.hash.slice(1)
      try { id = decodeURIComponent(id) } catch {}
      document.getElementById(id)?.scrollIntoView()
    }
    trackReading()
  })
  window.addEventListener("scroll", schedule, { signal, passive: true })
  window.addEventListener("resize", schedule, { signal })

  // Each interaction plays once. No timers run while someone is reading.
  for (const grove of document.querySelectorAll<HTMLButtonElement>(".grove")) {
    grove.addEventListener("click", () => {
      grove.classList.remove("awake")
      void grove.offsetWidth
      grove.classList.add("awake")
    }, { signal })
    grove.addEventListener("animationend", event => {
      if (event.animationName === "firefly-last") grove.classList.remove("awake")
    }, { signal })
  }
  window.addCleanup(() => {
    cancelAnimationFrame(frame)
    document.body.classList.remove("show-chapters")
  })
})
