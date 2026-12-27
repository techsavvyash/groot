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

document.addEventListener("nav", () => {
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
  const active = chapters.querySelector<HTMLElement>('[aria-current="page"]')
  const jump = document.querySelector<HTMLDetailsElement>(".jump")

  // Scrolling a link into view also moves the article. Scroll just the list.
  function revealChapter() {
    if (!active || !chapters?.clientHeight) return
    const y = active.getBoundingClientRect().top - chapters.getBoundingClientRect().top
    if (y < 0 || y + active.offsetHeight > chapters.clientHeight) {
      chapters.scrollTop += y - chapters.clientHeight / 3
    }
  }
  function setMenu(open: boolean, restoreFocus = true) {
    menu!.setAttribute("aria-expanded", String(open))
    menu!.setAttribute("aria-label", open ? "Close chapters" : "Open chapters")
    document.body.classList.toggle("show-chapters", open)
    if (open) {
      revealChapter()
      active?.focus({ preventScroll: true })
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
    const items = chapters.querySelectorAll<HTMLElement>("button, a")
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
