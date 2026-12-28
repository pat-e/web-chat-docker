'use strict'
// Untrusted text only reaches the page as text nodes and properties, never as
// HTML.

const $ = (id) => document.getElementById(id)
const { base, title: appTitle, maxUploadMb, suggestedColor } = document.body.dataset
const maxUpload = Number(maxUploadMb) * 1024 * 1024
const touch = matchMedia('(hover: none)')
const groupGap = 5 * 60 * 1000

function make(tag, props = {}, ...children) {
  const node = document.createElement(tag)
  for (const [name, value] of Object.entries(props)) {
    if (name.includes('-')) node.setAttribute(name, value)
    else node[name] = value
  }
  node.append(...children)
  return node
}

function icon(name) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  const use = document.createElementNS(ns, 'use')
  use.setAttribute('href', '#i-' + name)
  svg.append(use)
  return svg
}

function toast(text) {
  const note = make('p', { textContent: text })
  $('toasts').append(note)
  setTimeout(() => note.remove(), 5000)
}

const size = (n) => {
  if (n < 1024) return n + ' B'
  const units = ['KB', 'MB', 'GB']
  let unit = 0
  for (n /= 1024; n >= 1000 && unit < 2; unit++) n /= 1024
  return n.toFixed(1) + ' ' + units[unit]
}

const initials = (name) => {
  const words = name.split(' ')
  const first = (word) => Array.from(word)[0]
  return (words.length > 1 ? first(words[0]) + first(words.at(-1)) : first(name)).toUpperCase()
}

const avatar = (user) => make('span', { className: 'avatar c' + user.color, textContent: initials(user.name), 'aria-hidden': 'true' })

// ---------------------------------------------------------------------------
// State

let me = null // { key, name, color } once the server knows us
let rooms = [] // { name, description, unread }
let partners = [] // { key, name, color, unread, lastId }, latest first
let online = new Map() // key -> user
// A conversation is { key: '#home', room } or { key: '@sam', dm, name }.
let active = null
let messages = [] // of the active conversation, by id
let moreMessages = false
let found = null // { text, messages, more } while searching
let loading = null // { held } while the history loads
let outbox = [] // sent, but not confirmed: { cid, conv, text, file, node }
const drafts = new Map() // conversation key -> { text, files }
const typing = new Map() // conversation key -> Map(user key -> { name, until })

const peer = (m) => (m.from.key === me.key ? m.to : m.from)
const keyOf = (m) => (m.room ? '#' + m.room : '@' + peer(m).key)
const entry = (key) => (key[0] === '#' ? rooms.find((r) => '#' + r.name === key) : partners.find((p) => '@' + p.key === key))
const visible = () => document.visibilityState === 'visible'
const target = (conv) => (conv.room ? { room: conv.room } : { dm: conv.dm })
const byId = (id) => messages.find((m) => m.id === id) || found?.messages.find((m) => m.id === id)
const draft = () => {
  if (!drafts.has(active.key)) drafts.set(active.key, { text: '', files: [] })
  return drafts.get(active.key)
}

// ---------------------------------------------------------------------------
// Connection

let socket = null
let ready = false // the server has answered our hello
let attempts = 0
let retryAt = 0
let retryTimer = 0
let deadTimer = 0
let wanted = null // the hello to introduce ourselves with: { name, color, keepColor }
let renames = 0 // how often somebody changed their name since the page opened

function send(event) {
  if (socket?.readyState !== WebSocket.OPEN) return false
  socket.send(JSON.stringify(event))
  return true
}

function connect() {
  clearTimeout(retryTimer)
  retryAt = 0
  const current = new WebSocket(location.origin.replace(/^http/, 'ws') + base + '/ws')
  socket = current
  let opened = false
  current.onopen = () => {
    opened = true
    if (wanted) send({ type: 'hello', ...wanted })
    else showStatus()
  }
  current.onmessage = (e) => {
    if (socket !== current) return
    clearTimeout(deadTimer)
    deadTimer = 0
    receive(JSON.parse(e.data))
  }
  current.onclose = () => { if (socket === current) lost(opened) }
  showStatus()
}

function lost(opened) {
  clearTimeout(deadTimer)
  deadTimer = 0
  const old = socket
  socket = null
  old?.close()
  ready = false
  const delay = Math.min(30000, 1000 * 2 ** attempts++) * (0.75 + Math.random() / 2)
  retryAt = Date.now() + delay
  retryTimer = setTimeout(connect, delay)
  showStatus()
  // The browser does not tell scripts why it could not connect.
  if (!opened) api('/api/session').catch(() => {})
}

function reconnectNow() {
  if (socket) checkAlive()
  else connect()
}

// A phone that slept or changed networks may hold a connection that is dead.
function checkAlive() {
  if (deadTimer || !send({ type: 'ping' })) return
  deadTimer = setTimeout(() => lost(true), 6000)
}
setInterval(checkAlive, 20000)
addEventListener('online', reconnectNow)

let slowTimer = 0
function showStatus() {
  const box = $('status')
  clearTimeout(slowTimer)
  if (ready || (socket?.readyState === WebSocket.OPEN && !wanted)) {
    box.hidden = true
    return
  }
  const seconds = Math.ceil((retryAt - Date.now()) / 1000)
  if (retryAt && seconds > 0) {
    $('status-text').textContent = `No connection to the chat. Trying again in ${seconds} s.`
    slowTimer = setTimeout(showStatus, 1000)
    box.hidden = false
  } else {
    $('status-text').textContent = 'Connecting to the chat…'
    // Usually over before anybody could read it.
    if (box.hidden) slowTimer = setTimeout(() => { box.hidden = false }, 800)
  }
  $('retry').hidden = !retryAt
}
$('retry').onclick = reconnectNow

async function api(path, options) {
  const response = await fetch(base + path, options)
  if (response.status === 401) {
    location.href = base + '/login'
    throw new Error('Please sign in.')
  }
  const body = response.status === 204 ? null : await response.json()
  if (!response.ok) throw new Error(body.error)
  return body
}

function receive(e) {
  // The history that is loading may be older or newer than these events.
  // Running them afterwards, in order, is right in both cases.
  if (loading && (e.type === 'reactions' || e.type === 'deleted' || (e.type === 'message' && keyOf(e.message) === active.key))) {
    loading.held.push(e)
    return
  }
  handlers[e.type]?.(e)
}

const handlers = {
  welcome(e) {
    const known = me?.key === e.me.key
    me = e.me
    remember()
    ready = true
    attempts = 0
    if ($('identity').open) $('identity').close()
    showStatus()
    showMe()
    rooms = e.rooms
    partners = e.partners
    if (active && known && exists(active)) {
      load()
      renderSidebar()
    } else {
      open(active && exists(active) ? active : savedConversation())
    }
    for (const item of outbox) post(item)
  },
  error(e) {
    if (e.request === 'hello' || e.request === 'rename') {
      if (!$('identity').open) askIdentity()
      $('identity-error').textContent = e.message
      $('identity-error').hidden = false
      return
    }
    const item = e.cid && outbox.find((o) => o.cid === e.cid)
    if (item) {
      removeWaiting(item.cid)
      if (item.text && active.key === item.conv.key && !$('text').value) setText(item.text)
    }
    toast(e.message)
  },
  presence(e) {
    online = new Map(e.online.map((u) => [u.key, u]))
    renderSidebar()
    showHeading()
  },
  rooms_changed(e) {
    rooms = e.rooms
    partners = e.partners
    if (!active) return
    if (!exists(active)) {
      toast(`#${active.room} was deleted.`)
      open(savedConversation())
    } else if (e.cleared === '*' || (e.cleared && e.cleared === active.room)) {
      closeSearch()
      messages = []
      moreMessages = false
      layout()
      load()
    }
    renderSidebar()
    showHeading()
  },
  user_updated(e) {
    const { oldKey, user } = e
    const isMe = me.key === oldKey
    renames++
    if (isMe) {
      me = user
      remember()
      showMe()
      if ($('identity').open) $('identity').close()
    }
    for (const p of partners) if (p.key === oldKey) Object.assign(p, user)
    if (online.delete(oldKey)) online.set(user.key, user)
    // The conversation with the person, wherever we keep something for it.
    const old = personConv({ key: oldKey })
    const now = personConv(user)
    for (const conv of [active, ...outbox.map((o) => o.conv)]) if (conv?.key === old.key) Object.assign(conv, now)
    if (active?.key === now.key) store.set('conversation', JSON.stringify(active))
    if (loading?.key === old.key) loading.key = now.key
    move(drafts, old.key, now.key)
    move(typing, old.key, now.key)
    for (const people of typing.values()) {
      const t = move(people, oldKey, user.key)
      if (t) t.name = user.name
    }
    for (const m of [...messages, ...(found?.messages || [])]) {
      renamePerson(m, oldKey, user)
      renderPeople(m)
    }
    for (const held of loading?.held || []) renamePerson(held.message || held, oldKey, user)
    layout()
    renderSidebar()
    showHeading()
    showTyping()
    // The server may have answered under the new name before we knew it, and
    // then found nothing.
    if (active?.dm && (isMe || active.dm === user.key)) load()
  },
  message(e) {
    const m = e.message
    const key = keyOf(m)
    if (m.kind === 'system') {
      if (key === active.key) {
        upsert(m)
        layout()
      }
      return
    }
    const mine = m.from.key === me.key
    if (mine) removeWaiting(m.cid)
    typing.get(key)?.delete(m.from.key)
    showTyping()
    if (m.to) {
      const other = peer(m)
      const old = partners.find((p) => p.key === other.key)
      partners = [{ ...other, unread: old?.unread || 0, lastId: m.id }, ...partners.filter((p) => p !== old)]
    }
    const place = entry(key)
    if (key === active.key) {
      const known = messages.some((o) => o.id === m.id)
      upsert(m)
      layout()
      if (!mine && !known && !stick) showJump(true)
    }
    if (!mine && place) {
      if (key === active.key && visible()) markRead()
      else place.unread++
    }
    renderSidebar()
  },
  reactions(e) {
    for (const m of [...messages, ...(found?.messages || [])]) {
      if (m.id === e.id) {
        m.reactions = e.reactions
        renderReactions(m)
      }
    }
  },
  deleted(e) {
    const place = e.from.key !== me.key && entry(keyOf(e))
    if (place && place.unread && !messages.some((m) => m.id === e.id)) place.unread--
    messages = messages.filter((m) => m.id !== e.id)
    if (found) found.messages = found.messages.filter((m) => m.id !== e.id)
    if (actionsFor === e.id) closePopovers()
    layout()
    renderSidebar()
  },
  typing(e) {
    const key = e.room ? '#' + e.room : '@' + e.from.key
    if (!typing.has(key)) typing.set(key, new Map())
    typing.get(key).set(e.from.key, { name: e.from.name, until: Date.now() + 4500 })
    showTyping()
  },
  read(e) {
    const place = entry(e.room ? '#' + e.room : '@' + e.dm)
    if (place) place.unread = 0
    renderSidebar()
  },
}

// remember keeps who we are for the next connection. By then the color may have
// changed on another device, so it only counts if the server has forgotten us.
function remember() {
  wanted = { name: me.name, color: me.color, keepColor: true }
  store.set('user', JSON.stringify(wanted))
}

// move gives the value of a map another key, and returns it.
function move(map, from, to) {
  const value = map.get(from)
  if (value !== undefined && from !== to) {
    map.delete(from)
    map.set(to, value)
  }
  return value
}

// renamePerson updates a message, or an event about one.
function renamePerson(m, oldKey, user) {
  if (m.from?.key === oldKey) m.from = user
  if (m.to?.key === oldKey) m.to = user
  for (const r of m.reactions || []) {
    const i = r.keys.indexOf(oldKey)
    if (i < 0) continue
    r.keys[i] = user.key
    r.names[i] = user.name
  }
}

// ---------------------------------------------------------------------------
// Conversations

const roomConv = (name) => ({ key: '#' + name, room: name })
const personConv = (user) => ({ key: '@' + user.key, dm: user.key, name: user.name })
const exists = (conv) => (conv.room ? rooms.some((r) => r.name === conv.room) : conv.dm !== me.key)

function savedConversation() {
  try {
    const conv = JSON.parse(store.get('conversation'))
    if (conv?.key && exists(conv)) return conv
  } catch { /* fall through */ }
  return roomConv(rooms[0].name)
}

function open(conv) {
  if (active) draft().text = $('text').value
  active = conv
  store.set('conversation', JSON.stringify(conv))
  messages = []
  moreMessages = false
  stick = true
  closeSearch()
  closePopovers()
  toggleMenu(false)
  setText(draft().text)
  renderFiles()
  layout()
  renderOutbox()
  showHeading()
  showTyping()
  renderSidebar()
  load()
  if (!touch.matches) $('text').focus()
}

function historyPath(extra) {
  const q = new URLSearchParams(active.room ? { room: active.room } : { user: me.name, dm: active.dm })
  for (const [name, value] of Object.entries(extra)) if (value) q.set(name, value)
  return '/api/messages?' + q
}

// getPage gets a page of the active conversation. If somebody changed their
// name meanwhile, the answer may have the old one, so it asks again.
async function getPage(extra) {
  for (;;) {
    const before = renames
    const page = await api(historyPath(extra))
    if (before === renames) return page
  }
}

// load gets the latest messages, also after a reconnect. What is already on
// the page stays, so the reading position does too.
async function load() {
  const mine = (loading = { held: loading && active.key === loading.key ? loading.held : [], key: active.key })
  let page = null
  try {
    page = await getPage({})
  } catch (error) {
    if (loading === mine && ready) toast('Could not load the messages. ' + error.message)
  }
  if (loading !== mine) return
  loading = null
  if (page) {
    const oldest = page.messages[0]?.id ?? Infinity
    const overlaps = page.more && messages.some((m) => m.id >= oldest) && messages.some((m) => m.id < oldest)
    const older = overlaps ? messages.filter((m) => m.id < oldest) : []
    if (!overlaps) moreMessages = page.more
    messages = []
    for (const m of [...older, ...page.messages]) upsert(m)
    for (const m of page.messages) if (m.from.key === me.key) removeWaiting(m.cid)
    layout()
  }
  mine.held.forEach(receive)
  markRead()
}

$('older').onclick = async () => {
  const button = $('older')
  const conv = active
  const search = found
  const list = search ? search.messages : messages
  button.disabled = true
  try {
    const page = await getPage({ before: list[0]?.id, q: search?.text })
    if (conv !== active || search !== found) return
    if (search) {
      search.messages = [...page.messages, ...search.messages]
      search.more = page.more
      showCount()
    } else {
      page.messages.forEach(upsert)
      moreMessages = page.more
    }
    const box = $('scroller')
    const fromEnd = box.scrollHeight - box.scrollTop
    stick = false
    layout()
    box.scrollTop = box.scrollHeight - fromEnd
  } catch (error) {
    toast('Could not load older messages. ' + error.message)
  } finally {
    button.disabled = false
  }
}

// upsert keeps the list sorted. Nearly every message goes to the end.
function upsert(m) {
  let i = messages.length
  while (i && messages[i - 1].id > m.id) i--
  if (i && messages[i - 1].id === m.id) {
    messages[i - 1] = m
    renderReactions(m)
  } else {
    messages.splice(i, 0, m)
  }
}

let readTimer = 0
function markRead() {
  const place = active && entry(active.key)
  if (!ready || !place || !visible() || loading) return
  if (place.unread) {
    place.unread = 0
    renderSidebar()
  }
  const last = messages.findLast((m) => m.kind !== 'system' && m.from.key !== me.key)
  if (!last || last.id <= (place.readId || 0)) return
  place.readId = last.id
  const conv = active
  clearTimeout(readTimer)
  readTimer = setTimeout(() => send({ type: 'read', ...target(conv), id: last.id }), 200)
}

document.addEventListener('visibilitychange', () => {
  if (visible()) {
    reconnectNow()
    markRead()
    layout() // "Today" may have become "Yesterday"
  }
  showTitle()
})

// ---------------------------------------------------------------------------
// Sidebar and heading

function badge(count) {
  return make('span', { className: 'badge', textContent: count > 99 ? '99+' : count, 'aria-label': count + ' unread' })
}

function item(conv, picture, name, unread) {
  const button = make('button', { type: 'button', className: 'item' + (unread ? ' unread' : ''), onclick: () => {
    if (conv.key === active.key) toggleMenu(false)
    else open(conv)
  } }, picture, make('span', { className: 'grow label', textContent: name }))
  if (unread) button.append(badge(unread))
  if (conv.key === active?.key) button.setAttribute('aria-current', 'true')
  button.dataset.key = conv.key
  return make('li', {}, button)
}

function renderSidebar() {
  if (!me) return
  const focused = document.activeElement?.dataset?.key
  $('rooms').replaceChildren(...rooms.map((r) => item(roomConv(r.name), make('span', { className: 'hash', textContent: '#', 'aria-hidden': 'true' }), r.name, r.unread)))
  const others = [...online.values()].filter((u) => u.key !== me.key && !partners.some((p) => p.key === u.key))
  const people = [...partners, ...others]
  $('people').replaceChildren(...people.map((p) => {
    const here = online.get(p.key)
    const user = here || p
    const picture = make('span', { className: 'person' + (here ? ' online' : ''), title: here ? 'Online' : 'Offline' }, avatar(user))
    const row = item(personConv(user), picture, user.name, p.unread)
    if (here) row.firstChild.setAttribute('aria-description', 'Online')
    return row
  }))
  $('alone').hidden = [...online.keys()].some((key) => key !== me.key)
  if (focused) document.querySelector(`.item[data-key="${CSS.escape(focused)}"]`)?.focus()
  const elsewhere = [...rooms, ...partners].reduce((sum, p) => sum + p.unread, 0)
  $('menu-badge').hidden = !elsewhere
  $('menu-badge').textContent = elsewhere > 99 ? '99+' : elsewhere
  showTitle()
}

function showTitle() {
  const unread = [...rooms, ...partners].reduce((sum, p) => sum + p.unread, 0)
  document.title = (unread && !visible() ? `(${unread}) ` : '') + appTitle
}

function showHeading() {
  if (!active) return
  const room = active.room && rooms.find((r) => r.name === active.room)
  const person = online.get(active.dm) || partners.find((p) => p.key === active.dm)
  const name = active.room ? '# ' + active.room : person?.name || active.name
  $('title').textContent = name
  $('subtitle').textContent = room ? room.description : online.has(active.dm) ? 'Online' : 'Offline'
  $('text').placeholder = active.room ? 'Message #' + active.room : 'Message ' + name
}

function showMe() {
  $('me-name').textContent = me.name
  $('me-avatar').textContent = initials(me.name)
  $('me-avatar').className = 'avatar c' + me.color
}

function toggleMenu(show) {
  document.body.classList.toggle('menu', show)
  $('shade').hidden = !show
  $('open-menu').setAttribute('aria-expanded', show)
}
$('open-menu').onclick = () => toggleMenu(true)
$('shade').onclick = () => toggleMenu(false)

let typingTimer = 0
function showTyping() {
  clearTimeout(typingTimer)
  const people = typing.get(active?.key)
  const names = []
  for (const [key, t] of people || []) {
    if (t.until > Date.now()) names.push(t.name)
    else people.delete(key)
  }
  $('typing').textContent = names.length === 0 ? ''
    : names.length === 1 ? `${names[0]} is typing…`
      : names.length === 2 ? `${names[0]} and ${names[1]} are typing…` : 'Several people are typing…'
  if (names.length) typingTimer = setTimeout(showTyping, 1000)
}

// ---------------------------------------------------------------------------
// Messages

const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' })
const full = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeStyle: 'short' })
const nodes = new Map() // message id -> its element
const days = new Map() // day -> its divider

const dayOf = (time) => new Date(time).setHours(0, 0, 0, 0)

function dayName(day) {
  const date = new Date(day)
  const now = new Date()
  // Noon keeps clock changes out of it.
  const ago = Math.round((new Date(now).setHours(12, 0, 0, 0) - new Date(day).setHours(12, 0, 0, 0)) / 864e5)
  if (ago === 0) return 'Today'
  if (ago === 1) return 'Yesterday'
  const year = date.getFullYear() === now.getFullYear() ? undefined : 'numeric'
  return date.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long', year })
}

// layout brings the page in line with the list. It moves no element that
// stays, so a playing video goes on.
function layout() {
  const list = found ? found.messages : messages
  const wanted = []
  const used = new Set()
  let last = null // the message above, if the next one can join its group
  let lastDay = null
  for (const m of list) {
    const day = dayOf(m.at)
    if (lastDay !== day) {
      if (!days.has(day)) days.set(day, make('div', { className: 'day' }, make('span')))
      const divider = days.get(day)
      divider.firstChild.textContent = dayName(day)
      wanted.push(divider)
      last = null
      lastDay = day
    }
    if (!nodes.has(m.id)) nodes.set(m.id, messageNode(m))
    const node = nodes.get(m.id)
    wanted.push(node)
    used.add(m.id)
    if (m.kind === 'system') {
      last = null
      continue
    }
    node.classList.toggle('first', !last || last.from.key !== m.from.key || m.at - last.at > groupGap)
    last = m
  }
  const keep = new Set(wanted)
  const log = $('log')
  for (const child of [...log.children]) if (!keep.has(child)) child.remove()
  let next = log.firstChild
  for (const node of wanted) {
    if (node === next) next = next.nextSibling
    else log.insertBefore(node, next)
  }
  for (const m of messages) used.add(m.id)
  for (const id of nodes.keys()) if (!used.has(id)) nodes.delete(id)
  $('older').hidden = !(found ? found.more : moreMessages)
  $('empty').hidden = list.length > 0 || Boolean(loading && !found) || (!found && outbox.some((o) => o.conv.key === active?.key))
  $('empty').textContent = found ? 'Nothing found.' : 'No messages yet. Say hello!'
  if (stick) toEnd()
}

function messageNode(m) {
  if (m.kind === 'system') return make('p', { className: 'sys muted small', textContent: m.text, title: full.format(m.at) })
  const bubble = make('div', { className: 'bubble' })
  if (m.file) bubble.append(fileNode(m.file))
  if (m.text) bubble.append(textNode(m.text))
  bubble.append(make('time', { textContent: clock.format(m.at), title: full.format(m.at), dateTime: new Date(m.at).toISOString() }))
  const node = make('article', { className: 'msg' },
    avatar(m.from),
    make('div', { className: 'body' }, make('div'), bubble, make('div', { className: 'reactions' })),
    make('button', { type: 'button', className: 'icon more', 'aria-expanded': 'false' }, icon('smile')))
  node.dataset.id = m.id
  fillPeople(node, m)
  return node
}

// fillPeople shows who wrote a message and who reacted. It leaves the content
// alone, so a playing video goes on when somebody changes their name.
function fillPeople(node, m) {
  const mine = m.from.key === me.key
  node.classList.toggle('mine', mine)
  node.querySelector('.avatar').replaceWith(avatar(m.from))
  const name = node.querySelector('.body').firstChild
  name.className = 'name c' + m.from.color
  name.textContent = m.from.name
  node.querySelector('.more').setAttribute('aria-label', mine ? 'React or delete' : 'React')
  fillReactions(node, m)
}

function renderPeople(m) {
  const node = nodes.get(m.id)
  if (node && m.kind !== 'system') fillPeople(node, m)
}

const onlyEmoji = /^(?:\p{Extended_Pictographic}|\p{Emoji_Modifier}|\p{Regional_Indicator}|[\u200d\ufe0f\s]){1,14}$/u

function textNode(text) {
  const node = make('span', { className: 'text' + (onlyEmoji.test(text) ? ' jumbo' : '') })
  let end = 0
  for (const match of text.matchAll(/https?:\/\/[^\s<>"]+/gi)) {
    let link = match[0].replace(/[.,;:!?'*_~]+$/, '')
    // Drop a closing bracket that belongs to the sentence.
    for (const [left, right] of ['()', '[]', '{}']) {
      while (link.endsWith(right) && link.split(right).length > link.split(left).length) link = link.slice(0, -1).replace(/[.,;:!?]+$/, '')
    }
    try { new URL(link) } catch { continue }
    node.append(text.slice(end, match.index), make('a', { href: link, textContent: link, target: '_blank', rel: 'noopener noreferrer' }))
    end = match.index + link.length
  }
  node.append(text.slice(end))
  return node
}

function fileNode(file) {
  const url = base + '/' + file.path
  if (file.kind === 'image') {
    const image = make('img', { src: url, alt: file.name, loading: messages.length > 30 ? 'lazy' : 'eager' })
    return make('button', { type: 'button', className: 'photo', 'aria-label': 'Open photo ' + file.name, onclick: () => openPhoto(url, file.name) }, image)
  }
  if (file.kind === 'video') return make('video', { src: url, controls: true, preload: 'metadata', playsInline: true, title: file.name })
  if (file.kind === 'audio') return make('div', {}, make('b', { textContent: file.name }), make('audio', { src: url, controls: true, preload: 'metadata' }))
  return make('a', { className: 'file', href: url, download: file.name }, icon('file'),
    make('span', { className: 'grow' }, make('b', { textContent: file.name }), make('span', { className: 'muted small', textContent: size(file.size) })))
}

function fillReactions(node, m) {
  node.querySelector('.reactions').replaceChildren(...m.reactions.map((r) => {
    const mine = r.keys.includes(me.key)
    return make('button', {
      type: 'button', className: 'chip' + (mine ? ' on' : ''), textContent: `${r.emoji} ${r.keys.length}`, title: r.names.join(', '),
      'aria-pressed': mine, 'aria-label': `${r.emoji} ${r.names.join(', ')}`, onclick: () => react(m.id, r.emoji),
    })
  }))
}

function renderReactions(m) {
  const node = nodes.get(m.id)
  if (node && m.kind !== 'system') fillReactions(node, m)
}

function react(id, emoji) {
  if (!ready || !send({ type: 'react', id, emoji })) toast('Not connected. Please try again in a moment.')
}

// Scrolling. While stick is set, the latest message stays in view, also when
// photos load or the keyboard opens.
let stick = true
let lastTop = 0
function toEnd() {
  const box = $('scroller')
  box.scrollTop = box.scrollHeight
  lastTop = box.scrollTop
}
$('scroller').addEventListener('scroll', () => {
  const box = $('scroller')
  const gap = box.scrollHeight - box.scrollTop - box.clientHeight
  // The gap also grows when a photo loads. Only scrolling up lets go of the end.
  if (gap < 60) stick = true
  else if (box.scrollTop < lastTop) stick = false
  lastTop = box.scrollTop
  if (stick) $('jump').hidden = true
  else if (gap > 600) showJump(false)
}, { passive: true })
const resized = new ResizeObserver(() => { if (stick) toEnd() })
resized.observe($('messages'))
resized.observe($('scroller'))

function showJump(fresh) {
  if (fresh || $('jump').hidden) $('jump-text').textContent = fresh ? 'New messages' : 'Latest'
  $('jump').hidden = false
}
$('jump').onclick = () => { stick = true; $('jump').hidden = true; toEnd() }

// ---------------------------------------------------------------------------
// Search

let searchTimer = 0
$('open-search').onclick = () => {
  if (!$('search').hidden) return closeSearch()
  $('search').hidden = false
  $('open-search').setAttribute('aria-expanded', 'true')
  $('search-text').focus()
}
$('close-search').onclick = closeSearch
$('search-text').oninput = () => { clearTimeout(searchTimer); searchTimer = setTimeout(search, 250) }
$('search').onsubmit = (e) => { e.preventDefault(); clearTimeout(searchTimer); search() }

let searches = 0
async function search() {
  const text = $('search-text').value.trim()
  const run = ++searches
  if (!text) {
    endSearch()
    return
  }
  try {
    const page = await getPage({ q: text })
    if (run !== searches) return
    found = { text, messages: page.messages, more: page.more }
    stick = true
    showCount()
    layout()
  } catch (error) {
    toast('Search failed. ' + error.message)
  }
}

function showCount() {
  $('search-count').textContent = found.messages.length + (found.more ? '+' : '') + ' found'
}

function endSearch() {
  $('search-count').textContent = ''
  if (!found) return
  found = null
  stick = true
  layout()
}

function closeSearch() {
  searches++
  clearTimeout(searchTimer)
  $('search').hidden = true
  $('search-text').value = ''
  $('open-search').setAttribute('aria-expanded', 'false')
  endSearch()
}

// ---------------------------------------------------------------------------
// Composer

function setText(text) {
  $('text').value = text
  grow()
}

function grow() {
  const box = $('text')
  box.style.height = 'auto'
  box.style.height = box.scrollHeight + 'px'
  const files = active ? draft().files : []
  $('send').disabled = (!box.value.trim() && !files.length) || files.some((f) => !f.saved)
}

let typedAt = 0
$('text').addEventListener('input', () => {
  grow()
  if (ready && $('text').value.trim() && Date.now() - typedAt > 2500) {
    typedAt = Date.now()
    send({ type: 'typing', ...target(active) })
  }
})
$('text').addEventListener('keydown', (e) => {
  // On a phone, Enter starts a new line and the button sends.
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing || touch.matches) return
  e.preventDefault()
  submit()
})
$('composer').onsubmit = (e) => { e.preventDefault(); submit() }
// Keep the keyboard of a phone open.
$('send').onpointerdown = (e) => { if (document.activeElement === $('text')) e.preventDefault() }

function submit() {
  const { files } = draft()
  if (files.some((f) => !f.saved)) return toast('Please wait until the upload is done.')
  const text = $('text').value.trim()
  if (!text && !files.length) return
  closeSearch()
  closePopovers()
  const parts = files.length ? files.map((f, i) => ({ file: f.saved, text: i ? '' : text })) : [{ text }]
  for (const part of parts) {
    const cid = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => b.toString(16).padStart(2, '0')).join('')
    const waiting = { cid, conv: active, ...part }
    outbox.push(waiting)
    post(waiting)
  }
  files.forEach((f) => f.preview && URL.revokeObjectURL(f.preview))
  drafts.delete(active.key)
  typedAt = 0
  stick = true
  setText('')
  renderFiles()
  renderOutbox()
  layout()
}

// The server saves a cid once, so sending again after a reconnect is safe.
function post(waiting) {
  if (ready) send({ type: 'send', ...target(waiting.conv), text: waiting.text, upload: waiting.file?.id || '', cid: waiting.cid })
}

function removeWaiting(cid) {
  const count = outbox.length
  outbox = outbox.filter((o) => o.cid !== cid)
  if (outbox.length !== count) renderOutbox()
}

function renderOutbox() {
  $('outbox').replaceChildren(...outbox.filter((o) => o.conv.key === active.key).map((o) => {
    const bubble = make('div', { className: 'bubble waiting' })
    if (o.file) bubble.append(make('div', {}, o.file.name))
    if (o.text) bubble.append(textNode(o.text))
    bubble.append(make('span', { className: 'state', textContent: 'Sending…' }))
    return make('div', { className: 'msg mine' }, make('div', { className: 'body' }, bubble))
  }))
}

// ---------------------------------------------------------------------------
// Files

function addFiles(list) {
  if (!active) return
  const { files } = draft()
  for (const file of list) {
    if (file.size > maxUpload) {
      toast(`${file.name} is larger than ${maxUploadMb} MB.`)
      continue
    }
    if (!file.size) {
      toast(`${file.name} is empty or a folder.`)
      continue
    }
    const added = { name: file.name, size: file.size, progress: 0, saved: null }
    if (/^image\/(jpeg|png|gif|webp)$/.test(file.type)) added.preview = URL.createObjectURL(file)
    files.push(added)
    upload(file, added, files)
  }
  renderFiles()
  if (!touch.matches) $('text').focus()
}

function upload(file, added, files) {
  const request = new XMLHttpRequest() // fetch does not report progress
  added.request = request
  const form = new FormData()
  form.append('file', file)
  request.open('POST', base + '/api/uploads')
  request.responseType = 'json'
  request.upload.onprogress = (e) => {
    added.progress = e.loaded / e.total
    if (added.bar) added.bar.value = added.progress
  }
  request.onloadend = () => {
    if (!files.includes(added)) return // removed
    if (request.status === 201) {
      added.saved = request.response
    } else {
      files.splice(files.indexOf(added), 1)
      if (request.status === 401) location.href = base + '/login'
      toast(`${file.name} was not uploaded. ` + (request.response?.error || 'Please check the connection.'))
    }
    renderFiles()
  }
  request.send(form)
}

function renderFiles() {
  const { files } = draft()
  $('attachments').hidden = !files.length
  $('attachments').replaceChildren(...files.map((f) => {
    const row = make('li', {}, f.preview ? make('img', { src: f.preview, alt: '' }) : icon('file'),
      make('span', { className: 'grow' }, make('b', { textContent: f.name }), make('span', { className: 'muted small', textContent: size(f.size) })),
      make('button', { type: 'button', className: 'icon', 'aria-label': 'Remove ' + f.name, onclick: () => {
        files.splice(files.indexOf(f), 1)
        f.request.abort()
        if (f.preview) URL.revokeObjectURL(f.preview)
        renderFiles()
      } }, icon('close')))
    f.bar = null
    if (!f.saved) row.append(f.bar = make('progress', { value: f.progress, max: 1, 'aria-label': 'Upload' }))
    return row
  }))
  grow()
}

$('attach').onclick = () => $('files').click()
$('files').onchange = () => { addFiles([...$('files').files]); $('files').value = '' }

document.addEventListener('paste', (e) => {
  // Office programs add a picture of the text that was copied.
  if (!e.clipboardData.files.length || e.clipboardData.types.includes('text/plain') || document.querySelector('dialog[open]')) return
  e.preventDefault()
  addFiles([...e.clipboardData.files])
})

const hasFiles = (e) => e.dataTransfer?.types.includes('Files')
addEventListener('dragover', (e) => { if (hasFiles(e)) { e.preventDefault(); $('drop').hidden = !active } })
addEventListener('dragleave', (e) => { if (!e.relatedTarget) $('drop').hidden = true })
addEventListener('drop', (e) => {
  $('drop').hidden = true
  if (!hasFiles(e)) return
  e.preventDefault() // else the browser opens the file
  addFiles([...e.dataTransfer.files])
})

function openPhoto(url, name) {
  $('photo').src = url
  $('photo').alt = name
  $('photo-name').textContent = name
  $('photo-save').href = url + '?download'
  $('lightbox').showModal()
}
$('photo').onclick = $('photo-close').onclick = () => $('lightbox').close()
$('lightbox').onclose = () => $('photo').removeAttribute('src')

// ---------------------------------------------------------------------------
// Popovers: reactions and the emoji picker

const emojis = {
  Smileys: '😀 😁 😂 🤣 😊 🙂 🙃 😉 😍 🥰 😘 😋 😜 🤪 🤗 🤔 🤨 😐 😏 🙄 😬 😌 😴 🤤 😷 🤒 🥵 🥶 🥴 🤯 🥳 😎 🤓 😕 😮 😳 🥺 😢 😭 😱 😤 😡 🤬 😈 💩 👻 🤖',
  People: '👋 🤚 👌 🤏 🤞 🤟 🤙 👈 👉 👆 👇 👍 👎 👊 👏 🙌 🤝 🙏 💪 👀 🙈 🙉 🙊 🤷 🤦 💃 🕺 🛌 🛀',
  Hearts: '❤️ 🧡 💛 💚 💙 💜 🖤 🤍 💔 💕 💯 💥 ✨ ⭐ 🔥 🎉 🎂 🎁 🎈',
  Food: '☕ 🍵 🥛 🍺 🍷 🥂 🍞 🥐 🧀 🥚 🥓 🍔 🍟 🍕 🌮 🥗 🍝 🍜 🍣 🍚 🍎 🍌 🍓 🍋 🥑 🍅 🥕 🥔 🧅 🍫 🍪 🍦',
  Home: '🏠 🛒 🧺 🧹 🧻 🧼 🧽 🚿 🚽 🛋️ 🛏️ 🔑 🚪 📦 📬 💡 🔧 🔨 🗑️ ♻️ 🪴 🌱 🐱 🐶 🐟 📺 🎮 🎵 📷 💻 📱 🔋',
  'Out and about': '🚗 🚌 🚆 🚲 ✈️ 🏖️ ⛰️ ☀️ ⛅ 🌧️ ❄️ 🌈 🌙 ⏰ 📅 💰 🏥 ✅ ❌ ❓ ❗ ⚠️',
}
for (const [group, list] of Object.entries(emojis)) {
  $('emoji').append(make('h3', { textContent: group }), make('div', {}, ...list.split(' ').map((e) => make('button', { type: 'button', className: 'emoji', textContent: e }))))
}

let actionsFor = 0
let opener = null

function popover(box, button, anchor) {
  closePopovers()
  box.hidden = false
  opener = button
  button.setAttribute('aria-expanded', 'true')
  const rect = anchor.getBoundingClientRect()
  const { offsetWidth: width, offsetHeight: height } = box
  const clamp = (value, limit) => Math.max(8, Math.min(value, limit - 8))
  const above = rect.top - height - 6
  box.style.left = clamp(rect.left + rect.width / 2 - width / 2, innerWidth - width) + 'px'
  box.style.top = clamp(above < 8 ? rect.bottom + 6 : above, innerHeight - height) + 'px'
}

function closePopovers() {
  $('actions').hidden = $('emoji').hidden = true
  actionsFor = 0
  opener?.setAttribute('aria-expanded', 'false')
  opener = null
}

function openActions(node, anchor) {
  const m = byId(Number(node.dataset.id))
  if (!m) return
  $('delete').hidden = m.from.key !== me.key
  for (const button of $('actions').querySelectorAll('[data-react]')) {
    const mine = m.reactions.some((r) => r.emoji === button.dataset.react && r.keys.includes(me.key))
    button.classList.toggle('on', mine)
    button.setAttribute('aria-pressed', mine)
  }
  popover($('actions'), node.querySelector('.more'), anchor)
  actionsFor = m.id
}

$('log').addEventListener('click', (e) => {
  const node = e.target.closest('.msg')
  const more = e.target.closest('.more')
  const bubble = e.target.closest('.bubble')
  if (more) {
    const again = actionsFor === Number(node.dataset.id)
    closePopovers()
    if (!again) {
      openActions(node, more)
      if (e.detail === 0) $('actions').querySelector('button').focus() // keyboard
    }
  } else if (bubble && touch.matches && !e.target.closest('a, button, video, audio') && getSelection().isCollapsed) {
    openActions(node, bubble)
  } else {
    return
  }
  e.stopPropagation()
})

$('actions').addEventListener('click', async (e) => {
  const id = actionsFor
  const emoji = e.target.closest('[data-react]')?.dataset.react
  if (emoji) {
    closePopovers()
    react(id, emoji)
  } else if (e.target.closest('#delete')) {
    closePopovers()
    if (await ask('Delete this message for everyone?', 'Delete') && !send({ type: 'delete', id })) toast('Not connected. Please try again in a moment.')
  }
})

$('open-emoji').onclick = (e) => {
  e.stopPropagation()
  if ($('emoji').hidden) popover($('emoji'), $('open-emoji'), $('open-emoji'))
  else closePopovers()
}
$('emoji').onclick = (e) => {
  const button = e.target.closest('.emoji')
  if (!button) return
  const box = $('text')
  if (box.value.length + button.textContent.length > box.maxLength) return
  box.setRangeText(button.textContent, box.selectionStart, box.selectionEnd, 'end')
  box.dispatchEvent(new Event('input'))
}

document.addEventListener('click', (e) => { if (!e.target.closest('.popover')) closePopovers() })
$('scroller').addEventListener('scroll', () => { if (actionsFor) closePopovers() }, { passive: true })
addEventListener('resize', () => { if (actionsFor) closePopovers() })
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || document.querySelector('dialog[open]')) return
  if (opener) {
    const back = opener
    closePopovers()
    back.focus()
  } else if (document.body.classList.contains('menu')) toggleMenu(false)
  else if (!$('search').hidden) closeSearch()
})

// ---------------------------------------------------------------------------
// Who we are

// The server knows which colors are still free.
function defaultColor() {
  const color = Number.parseInt(suggestedColor, 10)
  return color >= 0 && color < 8 ? color : Math.floor(Math.random() * 8)
}

const hints = [
  'Your messages belong to your name. Use the same name on your other devices.',
  'Your past messages will show the new name too. To switch to a different person, sign out instead.',
]
let picked = false // a color was chosen, not just suggested

function askIdentity() {
  const first = !me
  picked = false
  const color = wanted?.color ?? defaultColor()
  $('name').value = wanted?.name || ''
  document.querySelector(`[name="color"][value="${color}"]`).checked = true
  $('identity-title').textContent = first ? 'Who is this?' : 'Change your name'
  $('identity-save').textContent = first ? 'Start chatting' : 'Save'
  $('identity-hint').textContent = hints[first ? 0 : 1]
  $('identity-cancel').hidden = first
  $('identity-error').hidden = true
  $('identity').showModal()
  $('name').select()
}
$('me').onclick = () => { toggleMenu(false); askIdentity() }
$('identity').addEventListener('click', (e) => { if (e.target.name === 'color') picked = true })
$('identity-cancel').onclick = () => $('identity').close()
$('identity').oncancel = (e) => { if (!me) e.preventDefault() }
$('identity').onclose = () => { if (!me) askIdentity() } // some browsers close it anyway
$('identity').querySelector('form').onsubmit = (e) => {
  e.preventDefault()
  const choice = { name: $('name').value.normalize('NFC'), color: Number(document.querySelector('[name="color"]:checked').value) }
  if (me && !ready) {
    $('identity-error').textContent = 'There is no connection to the chat right now.'
    $('identity-error').hidden = false
    return
  }
  if (me) {
    send({ type: 'rename', ...choice })
    return
  }
  choice.keepColor = !picked // this may be somebody who already has a color
  wanted = choice // for the next connection, if this one fails
  send({ type: 'hello', ...choice })
}

// Forget who we are and go offline. The browser then sends the form, which
// ends the session on the server.
$('logout').addEventListener('submit', () => {
  store.remove('user')
  store.remove('conversation')
  wanted = null
  ready = false
  clearTimeout(retryTimer)
  clearTimeout(deadTimer)
  const old = socket
  socket = null // so that its end does not start a new connection
  old?.close()
  // The back button may bring this page back as it was.
  addEventListener('pageshow', (e) => { if (e.persisted) location.reload() })
})

try {
  wanted = JSON.parse(store.get('user'))
  if (wanted) wanted.keepColor = true
} catch { /* ask again */ }
connect()
if (!wanted?.name) {
  wanted = null
  askIdentity()
}
