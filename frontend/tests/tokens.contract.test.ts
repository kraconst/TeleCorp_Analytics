import { http, HttpResponse } from 'msw';
import { describe, expect, it } from 'vitest';
import { setAuthToken } from '@/api/client';
import { createToken, listTokens, revokeToken } from '@/api/tokens';
import type { ApiToken, CreatedApiToken } from '@/types/api';
import { server } from './server';

const token: ApiToken = {
  id: 7, name: 'Cursor', user_id: 3, expires_at: '2027-01-18T00:00:00Z',
  last_used_at: null, revoked_at: null, created_at: '2026-12-19T00:00:00Z',
};

function expectSessionRequest(request: Request) {
  expect(new URL(request.url).search).toBe('');
  expect(request.headers.get('authorization')).toBe('Bearer session-jwt');
}

describe('API tokens contract', () => {
  it('lists the tokens with the session JWT and without company_id', async () => {
    setAuthToken('session-jwt');
    server.use(http.get('*/api/tokens', ({ request }) => {
      expectSessionRequest(request);
      return HttpResponse.json([token]);
    }));
    await expect(listTokens()).resolves.toEqual([token]);
  });

  it('posts the name and the lifetime and returns the secret', async () => {
    setAuthToken('session-jwt');
    const created: CreatedApiToken = {
      id: 7, name: 'Cursor', token: 'tca_example', expires_at: token.expires_at, created_at: token.created_at,
    };
    server.use(http.post('*/api/tokens', async ({ request }) => {
      expectSessionRequest(request);
      expect(await request.json()).toEqual({ name: 'Cursor', expires_in_days: 30 });
      return HttpResponse.json(created, { status: 201 });
    }));
    await expect(createToken({ name: 'Cursor', expires_in_days: 30 })).resolves.toEqual(created);
  });

  it('revokes a token by id and accepts 204 without a body', async () => {
    setAuthToken('session-jwt');
    server.use(http.delete('*/api/tokens/7', ({ request }) => {
      expectSessionRequest(request);
      return new HttpResponse(null, { status: 204 });
    }));
    await expect(revokeToken(7)).resolves.toBeNull();
  });

  it('keeps the HTTP status of errors', async () => {
    server.use(http.post('*/api/tokens', () => HttpResponse.json({ error: 'limit reached' }, { status: 409 })));
    await expect(createToken({ name: 'Cursor' })).rejects.toMatchObject({ status: 409, message: 'limit reached' });
  });
});
