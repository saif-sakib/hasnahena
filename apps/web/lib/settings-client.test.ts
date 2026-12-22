import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const getValidatedClientTokenMock = vi.fn<() => string | null>();

vi.mock('@/lib/client-auth', () => ({
  getValidatedClientToken: () => getValidatedClientTokenMock(),
}));

import { fetchSettings } from './settings-client';

describe('fetchSettings', () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    getValidatedClientTokenMock.mockReset();
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('attaches Authorization header and no-store cache by default when signed in', async () => {
    getValidatedClientTokenMock.mockReturnValue('jwt-token-123');
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ 'org.name': 'Hasnahena' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const data = await fetchSettings();

    expect(data).toEqual({ 'org.name': 'Hasnahena' });
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/settings', {
      cache: 'no-store',
      headers: { Authorization: 'Bearer jwt-token-123' },
    });
  });

  it('omits Authorization and forwards cache option when publicOnly is true', async () => {
    getValidatedClientTokenMock.mockReturnValue('jwt-token-123');
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ 'branding.dashboardLogo': 'https://res.cloudinary.com/demo/logo.png' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const data = await fetchSettings({ cache: 'default', publicOnly: true });

    expect(data).toEqual({
      'branding.dashboardLogo': 'https://res.cloudinary.com/demo/logo.png',
    });
    expect(getValidatedClientTokenMock).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/settings', {
      cache: 'default',
      headers: {},
    });
  });

  it('returns null when the response is not ok', async () => {
    getValidatedClientTokenMock.mockReturnValue(null);
    fetchMock.mockResolvedValue(new Response('Server error', { status: 500 }));

    const data = await fetchSettings();

    expect(data).toBeNull();
  });
});
