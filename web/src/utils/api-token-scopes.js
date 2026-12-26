export const apiTokenScopeOptions = Object.freeze([
  { value: 'GET /api/v1/user/instances', labelKey: 'user.apiTokens.scopeInstancesRead' },
  { value: 'POST /api/v1/user/instances', labelKey: 'user.apiTokens.scopeInstancesCreateAndAction' },
  { value: 'PUT /api/v1/user/instances', labelKey: 'user.apiTokens.scopeInstancesUpdate' },
  { value: 'GET /api/v1/user/traffic', labelKey: 'user.apiTokens.scopeTrafficRead' },
  { value: 'GET /api/v1/user/checkin', labelKey: 'user.apiTokens.scopeCheckinRead' },
  { value: 'POST /api/v1/user/checkin', labelKey: 'user.apiTokens.scopeCheckinWrite' },
  { value: 'GET /api/v1/user/profile', labelKey: 'user.apiTokens.scopeProfileRead' },
  { value: 'PUT /api/v1/user/profile', labelKey: 'user.apiTokens.scopeProfileUpdate' }
])

export function parseApiTokenScopeRestriction(value) {
  if (typeof value !== 'string' || value.trim() === '') return []
  return [...new Set(value.split(',').map(scope => scope.trim()).filter(Boolean))]
}

export function normalizeApiTokenScopes(scopes) {
  if (!Array.isArray(scopes)) return []
  return [...new Set(scopes.map(scope => String(scope).trim()).filter(Boolean))]
}
