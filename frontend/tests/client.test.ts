import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  apiRequest,
  ApiError,
  clearAuthToken,
  getAuthToken,
  setAuthToken,
  setUnauthorizedHandler,
  withCompany,
} from '@/api/client';

afterEach(() => {
  clearAuthToken();
  setUnauthorizedHandler(null);
  vi.unstubAllGlobals();
});

describe('API client', () => {
  it('serializes only defined company query params', () => {
    const path = withCompany('/chats', 1, { status: 'new_lead', employee_id: undefined, unanswered: true });
    expect(path).toBe('/chats?company_id=1&status=new_lead&unanswered=true');
  });

  it('returns raw JSON without a data wrapper', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify([{ id: 1 }]), { status: 200 })));
    await expect(apiRequest<{ id: number }[]>('/accounts')).resolves.toEqual([{ id: 1 }]);
  });

  it('parses backend error payloads', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: 'employee is inactive' }), { status: 400 })));
    const promise = apiRequest('/employees');
    await expect(promise).rejects.toMatchObject({ status: 400, message: 'employee is inactive' });
    await promise.catch((error: unknown) => expect(error).toBeInstanceOf(ApiError));
  });

  it('turns HTML proxy failures into readable errors', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('<html>Bad gateway</html>', { status: 502 })));
    await expect(apiRequest('/health')).rejects.toMatchObject({ status: 502, message: 'Сервер временно недоступен' });
  });

  it('attaches stored Bearer token unless skipAuth is true', async () => {
    setAuthToken('jwt-token-123');
    expect(getAuthToken()).toBe('jwt-token-123');
    const fetchMock = vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ ok: true }), { status: 200 })));
    vi.stubGlobal('fetch', fetchMock);

    await apiRequest('/me');
    expect(fetchMock.mock.calls[0][1].headers).toMatchObject({ Authorization: 'Bearer jwt-token-123' });

    await apiRequest('/auth/login', { method: 'POST', body: { email: 'a@b.c', password: 'secret' }, skipAuth: true });
    expect(fetchMock.mock.calls[1][1].headers).not.toHaveProperty('Authorization');
  });

  it('triggers unauthorized handler on 401 except when skipAuth is true', async () => {
    const onUnauthorized = vi.fn();
    setUnauthorizedHandler(onUnauthorized);
    vi.stubGlobal('fetch', vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ error: 'unauthorized' }), { status: 401 }))));

    await expect(apiRequest('/accounts')).rejects.toMatchObject({ status: 401, message: 'unauthorized' });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    await expect(apiRequest('/auth/login', { method: 'POST', body: {}, skipAuth: true })).rejects.toMatchObject({ status: 401 });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it.each([false, true])('blocks requests after failed token storage (previous session: %s)', async (previous) => {
    if (previous) setAuthToken('previous-token');
    const write = vi.spyOn(Storage.prototype, 'setItem').mockImplementationOnce(() => {
      throw new DOMException('Storage denied', 'QuotaExceededError');
    });
    const fetchMock = vi.fn().mockImplementation(() => Promise.resolve(new Response('{}')));
    vi.stubGlobal('fetch', fetchMock);

    try {
      expect(setAuthToken('rejected-token')).toBe(false);
      expect(getAuthToken()).toBeNull();
      await expect(apiRequest('/me')).rejects.toMatchObject({ status: 401 });
      expect(fetchMock).not.toHaveBeenCalled();
      await apiRequest('/auth/login', { method: 'POST', skipAuth: true });
      expect(fetchMock.mock.calls[0][1].headers).not.toHaveProperty('Authorization');
    } finally {
      write.mockRestore();
      setAuthToken('retry-token');
    }
    await apiRequest('/me');
    expect(fetchMock.mock.calls[1][1].headers).toMatchObject({ Authorization: 'Bearer retry-token' });
  });

  it('ignores a delayed 401 from a previous auth session', async () => {
    const onUnauthorized = vi.fn();
    setUnauthorizedHandler(onUnauthorized);
    setAuthToken('previous-token');
    let respond!: (response: Response) => void;
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>((resolve) => { respond = resolve; })));

    const request = apiRequest('/me');
    setAuthToken('current-token');
    respond(new Response(JSON.stringify({ error: 'unauthorized' }), { status: 401 }));

    await expect(request).rejects.toMatchObject({ status: 401 });
    expect(onUnauthorized).not.toHaveBeenCalled();
    expect(getAuthToken()).toBe('current-token');
  });
});
