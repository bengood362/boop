import { expect, test } from 'vitest'
import html from '../../index.html?raw'
import css from '../app.css?raw'

test('the viewport does not zoom, so focusing a text box on iOS keeps the page size', () => {
  const viewport = html.match(/<meta name="viewport" content="([^"]*)"/)![1].split(',').map((s) => s.trim())
  expect(viewport).toEqual(['width=device-width', 'initial-scale=1.0', 'maximum-scale=1.0', 'user-scalable=no'])
})

test('every element allows touch scrolling but not touch zoom', () => {
  const rules = [...css.matchAll(/^([^{}\n]+)\{[^{}]*touch-action:\s*([^;]+);/gm)].map((m) => [m[1].trim(), m[2].trim()])
  // On `*`, not `html`: WebKit resets touch-action inside scrolling boxes.
  expect(rules).toEqual([['*', 'pan-x pan-y']])
})
