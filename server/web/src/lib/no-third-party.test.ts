import { expect, test } from 'vitest'
import html from '../../index.html?raw'
import css from '../app.css?raw'

// The UI is self-hosted: opening it must not contact anyone else.
test('page and stylesheet load nothing from another origin', () => {
  expect(html).not.toMatch(/(?:href|src)="(?:https?:)?\/\//)
  expect(css).not.toMatch(/(?:url\(|@import\s)\s*['"]?(?:https?:)?\/\//)
  expect(css).toContain('Figtree-Regular.ttf')
})
