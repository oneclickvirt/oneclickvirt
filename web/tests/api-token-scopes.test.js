import assert from 'node:assert/strict'
import test from 'node:test'
import { apiTokenScopeOptions, normalizeApiTokenScopes, parseApiTokenScopeRestriction } from '../src/utils/api-token-scopes.js'

test('API token scope options include practical user routes', () => {
  assert.ok(apiTokenScopeOptions.some(option => option.value === 'GET /api/v1/user/instances'))
  assert.ok(apiTokenScopeOptions.some(option => option.value === 'POST /api/v1/user/checkin'))
})

test('API token scope input parses and removes empty or duplicate values', () => {
  assert.deepEqual(parseApiTokenScopeRestriction('GET /api/v1/user/instances, POST /api/v1/user/checkin'), [
    'GET /api/v1/user/instances',
    'POST /api/v1/user/checkin'
  ])
  assert.deepEqual(parseApiTokenScopeRestriction(''), [])
  assert.deepEqual(normalizeApiTokenScopes([' GET /api/v1/user/instances ', '', 'GET /api/v1/user/instances']), [
    'GET /api/v1/user/instances'
  ])
})
