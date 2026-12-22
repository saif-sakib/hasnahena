import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiRequestError } from './api';
import { clearClientAuthState, getValidatedClientToken, setClientAuthToken } from './client-auth';

function encodeJwt(payload: Record<string, unknown>): string {
  const header = Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).toString('base64url');
  const body = Buffer.from(JSON.stringify(payload)).toString('base64url');
  return `${header}.${body}.test-signature`;
}

function isUnauthorizedApiErrorCheck(error: unknown): boolean {
  return error instanceof ApiRequestError && error.status === 401;
}

describe('client-auth', () => {
  let store: Map<string, string>;
  let cookies: Map<string, string>;
  let dispatchEventMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    store = new Map();
    cookies = new Map();
    dispatchEventMock = vi.fn();

    vi.stubGlobal('Event', class {
      constructor(readonly type: string) {}
    });

    vi.stubGlobal('localStorage', {
      getItem: (key: string) => store.get(key) ?? null,
      setItem: (key: string, value: string) => {
        store.set(key, value);
      },
      removeItem: (key: string) => {
        store.delete(key);
      },
    });

    vi.stubGlobal('document', {
      get cookie() {
        return Array.from(cookies.entries())
          .map(([k, v]) => `${k}=${v}`)
          .join('; ');
      },
      set cookie(assignment: string) {
        const [pair, ...attrs] = assignment.split(';').map((part) => part.trim());
        const eqIdx = pair.indexOf('=');
        if (eqIdx === -1) return;
        const name = pair.slice(0, eqIdx);
        const value = pair.slice(eqIdx + 1);
        const isExpired = attrs.some((attr) => attr.toLowerCase().startsWith('expires=thu, 01 jan 1970'));
        if (isExpired || value === '') {
          cookies.delete(name);
        } else {
          cookies.set(name, value);
        }
      },
    });

    vi.stubGlobal('window', {
      location: { protocol: 'http:', hostname: 'localhost' },
      dispatchEvent: dispatchEventMock,
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('returns the valid token from localStorage when present', () => {
    const token = encodeJwt({ sub: 'admin-1', role: 'ADMIN', exp: Math.floor(Date.now() / 1000) + 3600 });
    store.set('hn_access_token', token);

    expect(getValidatedClientToken()).toBe(token);
  });

  it('falls back to hn_access_token cookie when localStorage is empty and restores localStorage', () => {
    const token = encodeJwt({ sub: 'admin-1', role: 'ADMIN', exp: Math.floor(Date.now() / 1000) + 3600 });
    cookies.set('hn_access_token', token);

    expect(getValidatedClientToken()).toBe(token);
    expect(store.get('hn_access_token')).toBe(token);
  });

  it('clears both localStorage and cookie when the token is expired or malformed', () => {
    const expired = encodeJwt({ sub: 'admin-1', role: 'ADMIN', exp: Math.floor(Date.now() / 1000) - 60 });
    cookies.set('hn_access_token', expired);

    expect(getValidatedClientToken()).toBeNull();
    expect(store.has('hn_access_token')).toBe(false);
    expect(cookies.has('hn_access_token')).toBe(false);

    store.set('hn_access_token', 'not-a-valid-jwt');
    cookies.set('hn_access_token', 'not-a-valid-jwt');

    expect(getValidatedClientToken()).toBeNull();
    expect(store.has('hn_access_token')).toBe(false);
    expect(cookies.has('hn_access_token')).toBe(false);
  });

  it('clears both stores on clearClientAuthState so subsequent reads return null', () => {
    const token = encodeJwt({ sub: 'admin-1', role: 'ADMIN', exp: Math.floor(Date.now() / 1000) + 3600 });
    setClientAuthToken(token, 3600);
    expect(getValidatedClientToken()).toBe(token);

    clearClientAuthState();
    expect(store.has('hn_access_token')).toBe(false);
    expect(cookies.has('hn_access_token')).toBe(false);
    expect(getValidatedClientToken()).toBeNull();
  });

  it('treats only HTTP 401 ApiRequestError as unauthorized, not network aborts or 5xx errors', () => {
    expect(isUnauthorizedApiErrorCheck(new ApiRequestError('Unauthorized', 401, 'AUTH_INVALID_TOKEN'))).toBe(true);
    expect(isUnauthorizedApiErrorCheck(new TypeError('Failed to fetch'))).toBe(false);
    expect(isUnauthorizedApiErrorCheck(new DOMException('The operation was aborted.', 'AbortError'))).toBe(false);
    expect(isUnauthorizedApiErrorCheck(new ApiRequestError('Service Unavailable', 503))).toBe(false);

    const layout = readFileSync(join(__dirname, '..', 'components', 'layout', 'dashboard-layout.tsx'), 'utf8');
    expect(layout).toContain('isUnauthorizedApiError');
    expect(layout).toMatch(/error instanceof ApiRequestError && error\.status === 401/);
  });
});
