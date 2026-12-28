'use strict'
// Runs in the head, so the page never flashes in the wrong theme.
const store = {
  get(key) { try { return localStorage.getItem('webchat.' + key) } catch { return null } },
  set(key, value) { try { localStorage.setItem('webchat.' + key, value) } catch { /* private mode */ } },
  remove(key) { try { localStorage.removeItem('webchat.' + key) } catch { /* private mode */ } },
}

const systemDark = matchMedia('(prefers-color-scheme: dark)')

function applyTheme() {
  const saved = store.get('theme')
  const dark = saved ? saved === 'dark' : systemDark.matches
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  document.querySelector('meta[name="theme-color"]').content = dark ? '#1b211d' : '#e8ece4'
  const label = dark ? 'Switch to light mode' : 'Switch to dark mode'
  for (const toggle of document.querySelectorAll('[data-theme-toggle]')) {
    toggle.title = label
    toggle.setAttribute('aria-label', label)
    toggle.dataset.state = dark ? 'dark' : 'light'
  }
}
applyTheme()
// The buttons do not exist yet while the head runs.
document.addEventListener('DOMContentLoaded', applyTheme)
systemDark.addEventListener('change', applyTheme)
addEventListener('storage', applyTheme)

document.addEventListener('click', (e) => {
  if (!e.target.closest('[data-theme-toggle]')) return
  const next = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'
  // Back to the choice of the system: follow it again.
  store.set('theme', (next === 'dark') === systemDark.matches ? '' : next)
  document.documentElement.dataset.theme = next
  applyTheme()
})

// ask resolves to true when the user agrees.
function ask(text, yes) {
  const dialog = document.getElementById('confirm')
  document.getElementById('confirm-text').textContent = text
  document.getElementById('confirm-yes').textContent = yes
  dialog.returnValue = 'no'
  dialog.showModal()
  return new Promise((done) => {
    dialog.addEventListener('close', () => done(dialog.returnValue === 'yes'), { once: true })
  })
}
