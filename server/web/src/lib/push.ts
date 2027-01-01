import type { Status, TestResult } from './api'

/**
 * The native iOS app is optional, so `off` is a normal state: nothing is set and
 * nothing is paired. `problem` means someone uses it and pushes cannot work.
 */
export type NativeState = 'off' | 'problem' | 'on'

const APNS_SETTINGS = 4 // team, key, bundle, private key: what `apns.missing` can list

export function nativeState(s: Status): NativeState {
  if (s.apns.configured) return 'on'
  const untouched = (s.apns.missing?.length ?? 0) >= APNS_SETTINGS
  return untouched && s.pushable_devices === 0 ? 'off' : 'problem'
}

/** Devices an alert would be sent to right now. */
export function readyDevices(s: Status): number {
  return (s.web_push.configured ? s.web_push.subscriptions : 0) + (s.apns.configured ? s.pushable_devices : 0)
}

export const plural = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

export interface Outcome {
  tone: 'good' | 'warn' | 'bad'
  text: string
}

/** What a test notification did, in the order a person wants to know it. */
export function testOutcome(r: TestResult, ready: number): Outcome[] {
  if (r.deliveries.length === 0) {
    if (r.event.silenced) return [{ tone: 'warn', text: 'Event saved, but a silence rule stopped it from being sent.' }]
    if (ready > 0) return [{ tone: 'warn', text: "Event saved, but this project's push settings stopped it from being sent. Check them under Projects." }]
    return [{ tone: 'warn', text: 'Event saved, but nothing was sent: no device has notifications on.' }]
  }
  const out: Outcome[] = []
  const sent = r.deliveries.filter((d) => d.status === 'sent').length
  if (sent > 0) out.push({ tone: 'good', text: `Sent to ${plural(sent, 'device')}.` })
  for (const d of r.deliveries) {
    if (d.status === 'failed') out.push({ tone: 'bad', text: `${d.device_name || 'Device'}: ${d.error || 'push failed'}` })
    if (d.status === 'skipped') out.push({ tone: 'warn', text: `${d.device_name || 'Device'}: skipped. ${d.error ?? ''}`.trim() })
  }
  return out
}
