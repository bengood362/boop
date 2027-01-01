import { expect, test } from 'vitest'
import html from '../../index.html?raw'
import css from '../app.css?raw'
import qr from './ui/QR.svelte?raw'

const DARK = '@media (prefers-color-scheme: dark)'

function tokens(block: string): Record<string, string> {
  return Object.fromEntries([...block.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]))
}
const [lightCSS, darkCSS] = css.split(DARK)
const light = tokens(lightCSS)
const dark = { ...light, ...tokens(darkCSS) }

function resolve(theme: Record<string, string>, name: string): string {
  const alias = theme[name].match(/^var\((--[\w-]+)\)$/)
  return alias ? resolve(theme, alias[1]) : theme[name]
}
function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

// [surface, text tokens drawn on it]
const PAIRS: [string, string[]][] = [
  ...['--up-bg', '--up-bg-hover'].map((surface): [string, string[]] => [
    surface,
    [
      '--up-ink', '--up-text', '--up-text-secondary', '--up-text-muted', '--up-text-inactive', '--up-text-faint',
      '--up-accent', '--up-accent-hover', '--up-alt-mint', '--up-degraded-strong', '--up-outage-strong',
      '--boop-info-strong', '--boop-success-strong', '--boop-warning-strong', '--boop-error-strong', '--boop-critical-strong',
    ],
  ]),
  ['--up-accent-tint', ['--up-ink', '--up-text-secondary', '--up-text-faint', '--up-accent-hover']],
  ['--up-operational', ['--up-text-secondary']],
  ['--up-surface-dark', ['--up-text-on-dark']],
  ['--up-accent', ['--up-text-on-accent']],
  ['--up-accent-hover', ['--up-text-on-accent']],
  ['--up-disabled', ['--up-text-on-disabled']],
  ['--boop-success', ['--boop-success-text']],
  ['--boop-warning', ['--up-degraded-strong']],
  ['--boop-error', ['--up-outage-strong']],
]

test.each(PAIRS.flatMap(([surface, texts]) => texts.map((text) => [text, surface])))('dark: %s on %s meets WCAG AA', (text, surface) => {
  expect(contrast(resolve(dark, text), resolve(dark, surface))).toBeGreaterThanOrEqual(4.5)
})

test('index.html paints the page background before the stylesheet loads', () => {
  const [lightHead, darkHead] = html.match(/<style>([\s\S]*?)<\/style>/)![1].split(DARK)
  expect(lightHead).toContain(`background: ${light['--up-bg']};`)
  expect(darkHead).toContain(`background: ${dark['--up-bg']};`)
  expect(html).toContain('<meta name="color-scheme" content="light dark" />')
  // Browsers take the first theme-color whose media matches, so the dark one has to lead.
  expect(html.match(/<meta name="theme-color"[^>]*>/)![0]).toBe(`<meta name="theme-color" media="(prefers-color-scheme: dark)" content="${dark['--up-bg']}" />`)
})

test('the pairing QR code ignores the theme', () => {
  expect(qr).toContain("dark: '#1A1B25', light: '#FDFDFE'")
  expect(qr.match(/\.qr \{[^}]*\}/)![0]).toContain('background: #FDFDFE')
})
