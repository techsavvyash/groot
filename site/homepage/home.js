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

const example = document.querySelector("#start")
const button = example.querySelector("button")
const status = example.querySelector('[role="status"]')
let resetTimer

function resetFeedback() {
  clearTimeout(resetTimer)
  status.textContent = ""
  button.classList.remove("copied")
}

example.addEventListener("change", resetFeedback)
button.hidden = false
button.addEventListener("click", async () => {
  const input = example.querySelector("input:checked")
  const code = document.getElementById(input.value + "-commands")
  resetFeedback()
  try {
    await navigator.clipboard.writeText(code.textContent)
    if (!input.checked) return
    status.textContent = "Copied"
    button.classList.add("copied")
  } catch {
    if (!input.checked) return
    // Allow native copy when the browser denies clipboard access.
    const selection = window.getSelection()
    selection.selectAllChildren(code)
    status.textContent = "Select and copy manually"
  }
  resetTimer = setTimeout(resetFeedback, 2400)
})
