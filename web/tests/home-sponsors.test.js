import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const cssPath = fileURLToPath(new URL('../src/view/home/home.css', import.meta.url))
const css = readFileSync(cssPath, 'utf8')
const ibmRule = css.match(/\.supporter-card img\.supporter-logo-ibm\s*\{([^}]+)\}/)?.[1] || ''

test('IBM LinuxONE sponsor artwork keeps a light surface for dark theme contrast', () => {
  assert.match(ibmRule, /background-color:\s*#fff\s*;/)
  assert.match(ibmRule, /border-radius:\s*\d+px\s*;/)
})
