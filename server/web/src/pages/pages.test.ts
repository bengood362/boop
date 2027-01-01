import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import App from '../App.svelte'
import { router } from '../lib/router.svelte'

// The pages against a fake server, for someone with no Apple Developer account
// unless a test says otherwise.
const UNSET = { configured: false, error: 'missing APNS_TEAM_ID', missing: ['APNS_TEAM_ID', 'APNS_KEY_ID', 'APNS_BUNDLE_ID', 'APNS_PRIVATE_KEY_PATH'], environment: 'production' }
const ON = { configured: true, team_id: 'TEAM', key_id: 'KEY', bundle_id: 'com.example.Boop', environment: 'production' }
const APPLE = /APNs|APNS_|Apple Push|\.p8/

let server: { status: any; browsers: any[]; devices: any[]; deliveries: any[] }

function respond(path: string): unknown {
  if (path === '/api/v1/auth/me') return { auth_required: false, authenticated: true }
  if (path === '/api/v1/status') return { ...server.status, web_push: { configured: true, subscriptions: server.browsers.length }, devices: server.devices.length, pushable_devices: server.devices.length }
  if (path === '/api/v1/web-push/subscriptions') return { subscriptions: server.browsers }
  if (path === '/api/v1/web-push/config') return { enabled: true, public_key: 'AAAA' }
  if (path === '/api/v1/devices') return { devices: server.devices }
  if (path === '/api/v1/projects') return { projects: [{ id: 'p1', name: 'Home', icon: '', notify: true, min_level: 'info' }] }
  if (path === '/api/v1/silences') return { silences: [], silenced_events: 0 }
  if (path === '/api/v1/settings') return { retention_days: 90, redact_keys: [], default_redact_keys: [], setup_completed: true, mcp_enabled: false, mcp_token_set: false }
  if (path === '/api/v1/test') return { event: { silenced: false }, deliveries: server.deliveries, apns_configured: server.status.apns.configured, web_push_configured: true }
  return {}
}

const phone = { id: 'w1', name: 'iPhone Home Screen', created_at: '2027-01-01T00:00:00Z' }
const text = () => document.body.textContent ?? ''
/** Position of a heading on the page, so tests can compare order. */
const at = (heading: string) => [...document.querySelectorAll('h2')].findIndex((h) => h.textContent === heading)

function open(path: string) {
  router.navigate(path, true)
  render(App)
}

beforeEach(() => {
  server = {
    status: { version: 'test', database: 'ok', database_path: '/data/boop.db', base_url: 'https://boop.example.com', uptime_seconds: 1, apns: UNSET, projects: 1, events: 0, last_push: null, retention_days: 90, setup_completed: true, admin_auth: true },
    browsers: [],
    devices: [],
    deliveries: [],
  }
  vi.stubGlobal('fetch', vi.fn(async (path: string) => new Response(JSON.stringify(respond(path.split('?')[0])))))
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  vi.stubGlobal('scrollTo', () => {})
  vi.stubGlobal('localStorage', { getItem: () => null, setItem() {}, removeItem() {} })
  Element.prototype.animate = () => ({ cancel() {}, finished: Promise.resolve(), onfinish: null }) as unknown as Animation
  Element.prototype.getAnimations = () => []
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('walks through setup without mentioning APNs', async () => {
  server.status.setup_completed = false
  open('/setup')
  await screen.findByText('https://boop.example.com')
  expect([...document.querySelectorAll('.steps li')].map((li) => li.textContent?.slice(1))).toEqual(['Server', 'Notifications', 'First project', 'Test Boop'])
  for (let step = 0; step < 4; step++) {
    await fireEvent.click(document.querySelectorAll('.steps button')[step])
    if (step === 1) {
      expect(text()).toContain('Add to Home Screen')
      expect(text()).toContain('No device has notifications on yet')
    }
    expect(text()).not.toMatch(APPLE)
  }
})

it('still offers native pairing in setup when APNs is configured', async () => {
  server.status.apns = ON
  open('/setup')
  await screen.findByText('https://boop.example.com')
  await fireEvent.click(document.querySelectorAll('.steps button')[1])
  await screen.findByText('Pair app')
  expect(at('Get notifications on your phone')).toBeLessThan(at('Native iOS app (optional)'))
})

it('warns in the header only when no device has notifications on', async () => {
  open('/projects')
  await screen.findByText('No device has notifications on')
  expect(text()).not.toMatch(APPLE)
  cleanup()
  server.browsers = [phone]
  open('/projects')
  await screen.findByText('Notifying 1 device')
})

it('puts Web Push devices before the native app', async () => {
  server.browsers = [phone]
  server.devices = [{ id: 'd1', name: 'Native phone', platform: 'ios', push_registered: true, created_at: '2027-01-01T00:00:00Z' }]
  server.status.apns = ON
  open('/devices')
  await screen.findByText('iPhone Home Screen')
  await screen.findByText('Native phone')
  expect(at('Your devices')).toBeLessThan(at('Native iOS app (optional)'))
  expect(at('Native iOS app (optional)')).toBeLessThan(at('Paired native apps'))
  expect(document.querySelector('.notice.bad')).toBeNull()
})

it('reports a Web Push test as sent, and keeps APNs last in Settings', async () => {
  server.browsers = [phone]
  server.deliveries = [{ id: 'x', device_name: phone.name, transport: 'web_push', status: 'sent' }]
  open('/settings')
  await fireEvent.click(await screen.findByText('Send test notification'))
  await screen.findByText('Sent to 1 device.')
  await waitFor(() => expect(at('Redaction')).toBeGreaterThan(0))
  expect(text()).not.toContain('nothing was sent')
  expect(at('Notifications')).toBeLessThan(at('Test Boop'))
  expect(at('Native iOS app (optional)')).toBe(document.querySelectorAll('h2').length - 1)
  expect(document.querySelector('details')?.open).toBe(false)
})

it('points a broken native setup at what to fix', async () => {
  server.status.apns = { ...UNSET, error: 'missing APNS_KEY_ID', missing: ['APNS_KEY_ID'] }
  open('/settings')
  await screen.findByText('Native app push is off')
  await screen.findByText(/cannot receive pushes: missing APNS_KEY_ID/)
  expect(document.querySelector('details')?.open).toBe(true)
})
