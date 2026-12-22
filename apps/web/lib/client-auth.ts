import { parseJwtPayload } from './utils';

const TOKEN_KEY = 'hn_access_token';
const FORCE_PASSWORD_CHANGE_KEY = 'hn_force_password_change';

type JwtPayload = {
  exp?: number;
  role?: string;
};

/** Secure context (HTTPS or localhost)? */
function isSecureContext(): boolean {
  if (typeof window === 'undefined') return false;
  return window.location.protocol === 'https:' || 
         window.location.hostname === 'localhost' ||
         window.location.hostname === '127.0.0.1';
}

/** Clear all client-side auth state. */
export function clearClientAuthState(options?: { dispatchEvent?: boolean }) {
  if (typeof window === 'undefined') return;
  localStorage.removeItem(TOKEN_KEY);
  localStorage.removeItem(FORCE_PASSWORD_CHANGE_KEY);
  // Clear cookie with proper security attributes
  const secure = isSecureContext() && window.location.protocol === 'https:' ? '; Secure' : '';
  document.cookie = `hn_access_token=; path=/; expires=Thu, 01 Jan 1970 00:00:00 GMT; SameSite=Strict${secure}`;
  if (options?.dispatchEvent !== false) {
    window.dispatchEvent(new Event('auth-change'));
  }
}

/** Store the token in localStorage (client reads) and a cookie (proxy.ts gate). */
export function setClientAuthToken(token: string, expiresInSeconds?: number) {
  if (typeof window === 'undefined') return;
  localStorage.setItem(TOKEN_KEY, token);
  const maxAge =
    typeof expiresInSeconds === 'number' && Number.isFinite(expiresInSeconds) && expiresInSeconds > 0
      ? `; Max-Age=${Math.floor(expiresInSeconds)}`
      : '';
  // Use Secure flag in production, SameSite=Strict for CSRF protection
  const secure = isSecureContext() && window.location.protocol === 'https:' ? '; Secure' : '';
  document.cookie = `hn_access_token=${token}; path=/; SameSite=Strict${secure}${maxAge}`;
  window.dispatchEvent(new Event('auth-change'));
}

function readCookieToken(): string | null {
  if (typeof document === 'undefined') return null;
  for (const part of document.cookie.split(';')) {
    const trimmed = part.trim();
    if (!trimmed.startsWith(`${TOKEN_KEY}=`)) continue;
    const raw = trimmed.slice(TOKEN_KEY.length + 1).trim();
    if (!raw) return null;
    try {
      return decodeURIComponent(raw);
    } catch {
      return raw;
    }
  }
  return null;
}

/** The stored token, or null if missing, invalid or expired. */
export function getValidatedClientToken(): string | null {
  if (typeof window === 'undefined') return null;
  const stored = localStorage.getItem(TOKEN_KEY);
  const fromCookie = !stored ? readCookieToken() : null;
  const token = stored || fromCookie;
  if (!token) return null;

  const payload = parseJwtPayload<JwtPayload>(token);
  if (!payload || typeof payload.exp !== 'number') {
    clearClientAuthState();
    return null;
  }

  const now = Math.floor(Date.now() / 1000);
  if (payload.exp <= now) {
    clearClientAuthState();
    return null;
  }

  if (fromCookie) {
    try {
      localStorage.setItem(TOKEN_KEY, token);
    } catch {
      // Ignore storage quota or private-mode restrictions; cookie still holds the session.
    }
  }

  return token;
}

/** The role from the stored token. */
export function getClientRoleFromToken(): string {
  const token = getValidatedClientToken();
  if (!token) return 'member';
  const payload = parseJwtPayload<JwtPayload>(token);
  return payload?.role?.toLowerCase() || 'member';
}
