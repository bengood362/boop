import { describe, expect, it } from 'vitest'
import type { Delivery, Status, TestResult } from './api'
import { nativeState, readyDevices, testOutcome } from './push'

const ALL = ['APNS_TEAM_ID', 'APNS_KEY_ID', 'APNS_BUNDLE_ID', 'APNS_PRIVATE_KEY_PATH']

function status(apns: Partial<Status['apns']>, subscriptions = 0, pushable_devices = 0): Status {
  return { apns: { configured: false, environment: 'production', ...apns }, web_push: { configured: true, subscriptions }, pushable_devices } as Status
}

describe('nativeState', () => {
  it('treats an untouched server as normal', () => {
    expect(nativeState(status({ missing: ALL, error: 'missing ...' }, 1))).toBe('off')
  })
  it('flags what someone using the native app has to fix', () => {
    expect(nativeState(status({ missing: ALL.slice(1) }))).toBe('problem')
    expect(nativeState(status({ error: 'no such file' }))).toBe('problem')
    expect(nativeState(status({ missing: ALL }, 0, 1))).toBe('problem')
  })
  it('is on once configured', () => {
    expect(nativeState(status({ configured: true }))).toBe('on')
  })
})

describe('readyDevices', () => {
  it('counts native apps only when they can be reached', () => {
    expect(readyDevices(status({ missing: ALL }, 2, 1))).toBe(2)
    expect(readyDevices(status({ configured: true }, 2, 1))).toBe(3)
  })
})

describe('testOutcome', () => {
  const d = (over: Partial<Delivery>): Delivery => ({ device_name: 'iPhone', transport: 'web_push', status: 'sent', ...over }) as Delivery
  const result = (deliveries: Delivery[], silenced = false) => ({ deliveries, event: { silenced } }) as TestResult

  it('says Web Push delivered, with no word about native apps', () => {
    expect(testOutcome(result([d({})]), 1)).toEqual([{ tone: 'good', text: 'Sent to 1 device.' }])
  })
  it('reports each failure and skip next to what worked', () => {
    const out = testOutcome(
      result([d({}), d({ device_name: 'Laptop', status: 'failed', error: 'push service returned 500' }), d({ device_name: 'Old phone', transport: 'apns', status: 'skipped', error: 'APNs is not configured' })]),
      2,
    )
    expect(out.map((o) => o.tone)).toEqual(['good', 'bad', 'warn'])
    expect(out[1].text).toBe('Laptop: push service returned 500')
  })
  it('explains why nothing was sent', () => {
    expect(testOutcome(result([]), 0)[0].text).toContain('no device has notifications on')
    expect(testOutcome(result([]), 1)[0].text).toContain('push settings')
    expect(testOutcome(result([], true), 1)[0].text).toContain('silence rule')
  })
})
