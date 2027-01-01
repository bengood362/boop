import { expect, test } from 'vitest'
import html from '../../index.html?raw'
import css from '../app.css?raw'

const components = import.meta.glob<string>('../**/*.svelte', { query: '?raw', import: 'default', eager: true })

test('the viewport does not zoom, so focusing a text box on iOS keeps the page size', () => {
  const viewport = html.match(/<meta name="viewport" content="([^"]*)"/)![1].split(',').map((s) => s.trim())
  expect(viewport).toEqual(['width=device-width', 'initial-scale=1.0', 'maximum-scale=1.0', 'user-scalable=no'])
})

test('every element allows touch scrolling but not touch zoom', () => {
  const style = document.head.appendChild(document.createElement('style'))
  style.textContent = css
  const rules = [...style.sheet!.cssRules].filter((rule) => /touch-action\s*:/.test(rule.cssText)).map((rule) => rule.cssText.replace(/\s+/g, ' '))
  style.remove()
  // On `*`, not `html`: WebKit resets touch-action inside scrolling boxes. Outside any @media, so it always applies.
  expect(rules).toEqual(['* { touch-action: pan-x pan-y; }'])
})

test('no component sets its own touch-action', () => {
  expect(Object.keys(components).length).toBeGreaterThan(0)
  expect(Object.keys(components).filter((path) => /touch-action\s*:/.test(components[path]))).toEqual([])
})
