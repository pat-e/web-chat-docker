'use strict'
document.addEventListener('submit', async (e) => {
  const form = e.target
  if (!form.dataset.confirm) return
  e.preventDefault()
  if (await ask(form.dataset.confirm, form.dataset.yes)) form.submit()
})
// Do not repeat the notice when the page is reloaded.
if (location.search) history.replaceState(null, '', location.pathname)
