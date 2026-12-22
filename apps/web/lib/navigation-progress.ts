/**
 * Pure helpers for deciding when an anchor click initiates an in-app route
 * transition and for normalizing `pathname + search` across Next.js hooks and
 * DOM URL objects.
 */

export interface NavigationClickInput {
  href: string;
  currentOrigin: string;
  currentUrl: string;
  target?: string | null;
  hasDownload?: boolean;
  defaultPrevented?: boolean;
  button?: number;
  metaKey?: boolean;
  ctrlKey?: boolean;
  shiftKey?: boolean;
  altKey?: boolean;
}

/**
 * Normalizes a pathname and optional query string (`?a=1` or `a=1`) into a
 * canonical `pathname` or `pathname?query` string for reliable comparison.
 */
export function normalizeRouteUrl(pathname: string, search: string): string {
  const cleanPath = pathname || '/';
  const rawQuery = search.startsWith('?') ? search.slice(1) : search;
  if (!rawQuery) return cleanPath;
  const normalizedQuery = new URLSearchParams(rawQuery).toString();
  return normalizedQuery ? `${cleanPath}?${normalizedQuery}` : cleanPath;
}

/**
 * Returns true when an anchor click should show a pending navigation bar:
 * primary unmodified click on an in-origin HTTP(S) link whose path or query
 * differs from the current URL.
 */
export function shouldStartNavigation(input: NavigationClickInput): boolean {
  if (input.defaultPrevented) return false;
  if (input.button !== undefined && input.button !== 0) return false;
  if (input.metaKey || input.ctrlKey || input.shiftKey || input.altKey) return false;
  if (input.hasDownload) return false;

  const target = input.target?.trim().toLowerCase();
  if (target && target !== '_self') return false;

  const href = input.href.trim();
  if (!href) return false;

  let dest: URL;
  try {
    dest = new URL(href, input.currentOrigin);
  } catch {
    return false;
  }

  if (dest.protocol !== 'http:' && dest.protocol !== 'https:') return false;
  if (dest.origin !== input.currentOrigin) return false;

  const nextUrl = normalizeRouteUrl(dest.pathname, dest.search);
  return nextUrl !== input.currentUrl;
}
