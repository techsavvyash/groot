// Preserve bookmarks into the design overview that used to be served at /.
const overview = [
  "#groot-system-design", "#find-a-design-decision", "#the-problem",
  "#one-request-through-the-system", "#decisions-and-trade-offs",
  "#reading-order", "#what-has-been-exercised",
]
function followOverviewBookmark() {
  if (overview.includes(location.hash)) location.replace("/documentation" + location.hash)
}
window.addEventListener("hashchange", followOverviewBookmark)
followOverviewBookmark()

const terminal = document.querySelector("#start")
const tabs = [...terminal.querySelectorAll('[role="tab"]')]
const panels = tabs.map(tab => document.getElementById(tab.getAttribute("aria-controls")))
const copy = terminal.querySelector(".terminal button")
const status = terminal.querySelector('[role="status"]')
let active = 0
let resetTimer

function resetFeedback() {
  clearTimeout(resetTimer)
  status.textContent = ""
  copy.classList.remove("copied")
}

function select(index) {
  resetFeedback()
  active = index
  tabs.forEach((tab, i) => {
    tab.setAttribute("aria-selected", String(i === active))
    tab.tabIndex = i === active ? 0 : -1
    panels[i].hidden = i !== active
  })
  tabs[active].focus({ preventScroll: true })
}

tabs.forEach((tab, i) => {
  tab.addEventListener("click", () => select(i))
  tab.addEventListener("keydown", event => {
    const next = {
      ArrowLeft: (i + tabs.length - 1) % tabs.length,
      ArrowRight: (i + 1) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    }
    if (!Object.hasOwn(next, event.key)) return
    event.preventDefault()
    select(next[event.key])
  })
})

copy.hidden = false
copy.addEventListener("click", async () => {
  const code = panels[active]
  resetFeedback()
  try {
    await navigator.clipboard.writeText(code.textContent)
    if (code.hidden) return
    status.textContent = "Copied"
    copy.classList.add("copied")
  } catch {
    if (code.hidden) return
    window.getSelection().selectAllChildren(code)
    status.textContent = "Select and copy manually"
  }
  resetTimer = setTimeout(resetFeedback, 2400)
})
