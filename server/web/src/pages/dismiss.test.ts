import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/svelte'
import Inbox from './Inbox.svelte'
import EventDetail from './EventDetail.svelte'

// jsdom has no Web Animations API, which Svelte's transitions and animate: use.
Element.prototype.getAnimations = () => []
Element.prototype.animate = () => ({ cancel() {}, finished: Promise.resolve(), onfinish: null }) as unknown as Animation

const event = (id: string, title: string, archived = false) => ({
  id, title, archived, body: '', level: 'info', source: '', type: '', fingerprint: '', data: {}, silenced: false,
  project_id: 'prj_1', project_name: 'Demo', project_slug: 'demo', project_icon: '',
  occurred_at: '2026-01-01T10:00:00Z', created_at: '2026-01-01T10:00:00Z',
})

type Answer = { status?: number; body: unknown } | Promise<{ status?: number; body: unknown }>
let calls: string[] // "METHOD /path?query", without the /api/v1 prefix
let answer: (method: string, url: URL) => Answer | undefined

beforeEach(() => {
  calls = []
  history.replaceState(null, '', '/')
  vi.stubGlobal('fetch', async (path: string, init: { method: string }) => {
    const url = new URL(path, 'http://boop.test')
    url.pathname = url.pathname.replace('/api/v1', '')
    calls.push(`${init.method} ${url.pathname}${url.search}`)
    const a = (await answer(init.method, url)) ?? { body: { projects: [], deliveries: [] } }
    return new Response(JSON.stringify(a.body), { status: a.status ?? 200 })
  })
})

const posts = () => calls.filter((c) => c.startsWith('POST'))
const button = (name: string) => screen.findByRole('button', { name })
const pick = (label: string, value: string) => {
  const s = screen.getByLabelText(label) as HTMLSelectElement
  s.value = value
  s.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('Inbox', () => {
  it('dismisses a row with the filters it was listed with', async () => {
    answer = (m, u) => {
      if (m === 'POST') return { body: event('evt_a', 'A', true) }
      if (u.pathname === '/events') return { body: { events: [event('evt_a', 'A'), event('evt_b', 'B')] } }
    }
    render(Inbox)
    await button('Dismiss A')
    expect(calls).toContain('GET /events?archived=false&grouped=true&limit=50')
    pick('Level', 'info')
    await waitFor(() => expect(calls).toContain('GET /events?level=info&archived=false&grouped=true&limit=50'))
    ;(await button('Dismiss A')).click()
    await waitFor(() => expect(screen.queryByText('A')).toBeNull())
    expect(screen.getByText('B')).toBeTruthy()
    expect(posts()).toEqual(['POST /events/evt_a/archive?level=info&archived=false&grouped=true'])
  })

  it('puts a row back from the archive', async () => {
    answer = (m, u) => {
      if (m === 'POST') return { body: event('evt_a', 'A') }
      if (u.pathname === '/events') return { body: { events: u.searchParams.get('archived') === 'true' ? [event('evt_a', 'A', true)] : [] } }
    }
    render(Inbox)
    await screen.findByText('Nothing in the inbox')
    pick('View', 'true')
    ;(await button('Put back A')).click()
    await screen.findByText('Nothing in the archive')
    expect(posts()).toEqual(['POST /events/evt_a/unarchive?archived=true&grouped=true'])
  })

  it('keeps the row and shows the error when dismissing fails', async () => {
    answer = (m, u) => {
      if (m === 'POST') return { status: 500, body: { error: 'internal', message: 'something went wrong' } }
      if (u.pathname === '/events') return { body: { events: [event('evt_a', 'A')] } }
    }
    render(Inbox)
    ;(await button('Dismiss A')).click()
    await screen.findByText('something went wrong')
    expect((await button('Dismiss A')).hasAttribute('disabled')).toBe(false)
  })

  it('asks again when a refresh was under way during the dismissal', async () => {
    let stored = [event('evt_a', 'A'), event('evt_b', 'B')]
    let release = () => {}
    let hold = false
    answer = (m, u) => {
      if (m === 'POST') {
        stored = stored.slice(1)
        return { body: event('evt_a', 'A', true) }
      }
      if (u.pathname !== '/events') return
      const body = { events: [...stored] }
      if (!hold) return { body }
      hold = false
      return new Promise((r) => (release = () => r({ body })))
    }
    render(Inbox)
    await button('Dismiss A')
    hold = true
    ;(await button('Refresh')).click()
    ;(await button('Dismiss A')).click()
    await waitFor(() => expect(screen.queryByText('A')).toBeNull())
    const before = calls.length
    release()
    await waitFor(() => expect(calls.length).toBe(before + 1))
    await waitFor(async () => expect((await button('Refresh')).hasAttribute('disabled')).toBe(false))
    expect(screen.queryByText('A')).toBeNull()
  })

  it('moves a row by the filters it was listed with while a new list loads', async () => {
    answer = (m, u) => {
      if (m === 'POST') return { body: event('evt_a', 'A', true) }
      if (u.pathname !== '/events') return
      return u.searchParams.get('archived') === 'true' ? new Promise(() => {}) : { body: { events: [event('evt_a', 'A')] } }
    }
    render(Inbox)
    await button('Dismiss A')
    pick('View', 'true')
    await waitFor(() => expect(calls).toContain('GET /events?archived=true&grouped=true&limit=50'))
    ;(await button('Dismiss A')).click()
    await waitFor(() => expect(posts()).toEqual(['POST /events/evt_a/archive?archived=false&grouped=true']))
  })

  it('lists a row once when a refresh and the next page overlap', async () => {
    let release = () => {}
    let refreshed = false
    answer = (_, u) => {
      if (u.pathname !== '/events') return
      if (u.searchParams.get('before')) return new Promise((r) => (release = () => r({ body: { events: [event('evt_c', 'C'), event('evt_d', 'D')] } })))
      const events = refreshed ? [event('evt_b', 'B'), event('evt_c', 'C')] : [event('evt_b', 'B')]
      return { body: { events, next_cursor: events.at(-1)!.id } }
    }
    render(Inbox)
    ;(await button('Load more')).click()
    refreshed = true
    ;(await button('Refresh')).click()
    await screen.findByText('C')
    release()
    await screen.findByText('D')
    expect(screen.getAllByText('C')).toHaveLength(1)
  })

  it('opens silenced events from both places and marks the dismissed ones', async () => {
    history.replaceState(null, '', '/?silenced=true')
    answer = (m, u) => {
      if (m === 'POST') return { body: event('evt_a', 'A') }
      if (u.pathname === '/events') return { body: { events: [event('evt_a', 'A', true)] } }
    }
    render(Inbox)
    const back = await button('Put back A')
    expect(calls).toContain('GET /events?silenced=true&grouped=true&limit=50')
    expect(screen.getByText('archived')).toBeTruthy()
    back.click()
    await button('Dismiss A') // the row stays: this view lists both
    expect(screen.queryByText('archived')).toBeNull()
  })

  it('loads the next page when the last loaded row is dismissed', async () => {
    let first = true
    answer = (m, u) => {
      if (m === 'POST') return { body: event('evt_a', 'A', true) }
      if (u.pathname !== '/events') return
      const page = first ? { events: [event('evt_a', 'A')], next_cursor: 'evt_a' } : { events: [event('evt_b', 'B')] }
      first = false
      return { body: page }
    }
    render(Inbox)
    ;(await button('Dismiss A')).click()
    await button('Dismiss B')
  })
})

describe('EventDetail', () => {
  it('clears the error when a retry works', async () => {
    let fail = true
    answer = (m, u) => {
      if (m === 'POST' && fail) return { status: 500, body: { error: 'internal', message: 'something went wrong' } }
      if (u.pathname.startsWith('/events/evt_a') && !u.pathname.endsWith('deliveries')) return { body: event('evt_a', 'A', m === 'POST') }
    }
    render(EventDetail, { id: 'evt_a' })
    ;(await button('Dismiss')).click()
    await screen.findByText('something went wrong')
    fail = false
    ;(await button('Dismiss')).click()
    await button('Put back')
    expect(screen.queryByText('something went wrong')).toBeNull()
    expect(screen.getByRole('heading', { name: 'A' })).toBeTruthy()
  })

  it('dismisses only this event and puts it back', async () => {
    answer = (m, u) => {
      if (u.pathname.startsWith('/events/evt_a') && !u.pathname.endsWith('deliveries')) return { body: event('evt_a', 'A', u.pathname.endsWith('/archive')) }
    }
    render(EventDetail, { id: 'evt_a' })
    ;(await button('Dismiss')).click()
    const back = await button('Put back')
    expect(screen.getByText('archived')).toBeTruthy()
    await waitFor(() => expect(back.hasAttribute('disabled')).toBe(false))
    back.click()
    await button('Dismiss')
    expect(screen.queryByText('archived')).toBeNull()
    expect(posts()).toEqual(['POST /events/evt_a/archive', 'POST /events/evt_a/unarchive'])
  })
})
