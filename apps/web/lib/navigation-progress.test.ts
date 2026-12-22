import { describe, it, expect } from 'vitest';

import { normalizeRouteUrl, shouldStartNavigation } from './navigation-progress';

const ORIGIN = 'https://www.hasnahenafoundation.com';

describe('normalizeRouteUrl', () => {
  it('normalizes paths with and without query strings', () => {
    expect(normalizeRouteUrl('/', '')).toBe('/');
    expect(normalizeRouteUrl('/about', '')).toBe('/about');
    expect(normalizeRouteUrl('/login', '?next=/dashboard/member')).toBe(
      '/login?next=%2Fdashboard%2Fmember',
    );
    expect(normalizeRouteUrl('/login', 'next=/dashboard/member')).toBe(
      '/login?next=%2Fdashboard%2Fmember',
    );
    expect(normalizeRouteUrl('/login', '?')).toBe('/login');
  });
});

describe('shouldStartNavigation', () => {
  it('returns true for same-origin navigations to a different path', () => {
    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(true);

    expect(
      shouldStartNavigation({
        href: `${ORIGIN}/bn/login`,
        currentOrigin: ORIGIN,
        currentUrl: '/bn',
      }),
    ).toBe(true);

    expect(
      shouldStartNavigation({
        href: '/dashboard/admin/members',
        currentOrigin: ORIGIN,
        currentUrl: '/dashboard/admin',
        button: 0,
        target: '_self',
      }),
    ).toBe(true);
  });

  it('returns true when query params change on the same path', () => {
    expect(
      shouldStartNavigation({
        href: '/dashboard/admin/audit?page=2',
        currentOrigin: ORIGIN,
        currentUrl: '/dashboard/admin/audit',
      }),
    ).toBe(true);
  });

  it('returns false for identical route or same-page hash anchors', () => {
    expect(
      shouldStartNavigation({
        href: '/#how-it-works',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: '#how-it-works',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/about',
      }),
    ).toBe(false);
  });

  it('returns false for external origins and non-http protocols', () => {
    expect(
      shouldStartNavigation({
        href: 'https://example.com/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: 'mailto:info@hasnahenafoundation.com',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: 'tel:+8801712345678',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: 'javascript:void(0)',
        currentOrigin: ORIGIN,
        currentUrl: '/',
      }),
    ).toBe(false);
  });

  it('returns false for non-standard click modifiers, targets, downloads, and prevented events', () => {
    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
        target: '_blank',
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
        hasDownload: true,
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
        defaultPrevented: true,
      }),
    ).toBe(false);

    expect(
      shouldStartNavigation({
        href: '/about',
        currentOrigin: ORIGIN,
        currentUrl: '/',
        button: 1,
      }),
    ).toBe(false);

    for (const modifier of ['metaKey', 'ctrlKey', 'shiftKey', 'altKey'] as const) {
      expect(
        shouldStartNavigation({
          href: '/about',
          currentOrigin: ORIGIN,
          currentUrl: '/',
          [modifier]: true,
        }),
      ).toBe(false);
    }
  });
});
