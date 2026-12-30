import { http, HttpResponse } from 'msw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  cancelAccountConnect,
  confirmAccountConnect,
  createAccount,
  disconnectAccount,
  getAccount,
  getAccountConnectStatus,
  startAccountConnect,
  syncAccount,
} from '@/api/accounts';
import { listAlerts } from '@/api/alerts';
import { acceptInvite, confirmRegistration, getMe, inviteManager, loginUser, registerCompany, resendRegistrationCode } from '@/api/auth';
import { listChats } from '@/api/chats';
import { ApiError, clearAuthToken, setAuthToken } from '@/api/client';
import { updateCompany } from '@/api/company';
import { server } from './server';

afterEach(() => clearAuthToken());

describe('Wave 2 frontend-to-backend contracts', () => {
  it('explains how to resume an existing Telegram account without masking other conflicts', async () => {
    const input = { employee_id: 3, phone: '+10000000000' };
    for (const error of ['resource conflict', 'another conflict']) {
      server.use(http.post('*/api/accounts', () => HttpResponse.json({ error }, { status: 409 })));
      await expect(createAccount(1, input)).rejects.toMatchObject({
        status: 409,
        payload: { error },
        message: error === 'resource conflict' ? expect.stringContaining('уже добавлен') : error,
      });
    }
  });

  it('handles signup verification, login, /me, and emailed manager invitations', async () => {
    const pending = {
      verification_token: 'verification-token',
      masked_email: 'o***@alfa.ru',
      expires_at: '2026-12-01T00:10:00Z',
      resend_at: '2026-12-01T00:01:00Z',
    };
    server.use(
      http.post('*/api/auth/register', async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        expect(body.company_name).toBe('ООО Альфа');
        expect(body.no_reply_threshold).toBe(7_200_000_000_000);
        return HttpResponse.json(pending, { status: 202 });
      }),
      http.post('*/api/auth/register/resend', async ({ request }) => {
        expect(request.headers.get('authorization')).toBeNull();
        expect(await request.json()).toEqual({ verification_token: pending.verification_token, email: 'owner2@alfa.ru' });
        return HttpResponse.json({ ...pending, masked_email: 'o***2@alfa.ru' }, { status: 202 });
      }),
      http.post('*/api/auth/register/confirm', async ({ request }) => {
        expect(request.headers.get('authorization')).toBeNull();
        expect(await request.json()).toEqual({ verification_token: pending.verification_token, code: '012345' });
        return HttpResponse.json(
          {
            token: 'tok-reg',
            user: { id: 1, company_id: 5, email: 'owner@alfa.ru', role: 'owner', employee_id: 1, created_at: '2026-12-01T00:00:00Z' },
            company: { id: 5, name: 'ООО Альфа', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000, created_at: '2026-12-01T00:00:00Z' },
          },
          { status: 201 },
        );
      }),
      http.post('*/api/auth/login', async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        expect(body.email).toBe('owner@alfa.ru');
        return HttpResponse.json({
          token: 'tok-login',
          user: { id: 1, company_id: 5, email: 'owner@alfa.ru', role: 'owner', employee_id: 1, created_at: '2026-12-01T00:00:00Z' },
        });
      }),
      http.get('*/api/me', ({ request }) => {
        expect(request.headers.get('authorization')).toBe('Bearer tok-login');
        return HttpResponse.json({
          user: { id: 1, company_id: 5, email: 'owner@alfa.ru', role: 'owner', employee_id: 1, created_at: '2026-12-01T00:00:00Z' },
          company: { id: 5, name: 'ООО Альфа', timezone: 'Europe/Moscow', no_reply_threshold: 3_600_000_000_000, created_at: '2026-12-01T00:00:00Z' },
        });
      }),
      http.post('*/api/users/invite', async ({ request }) => {
        expect(request.headers.get('authorization')).toBe('Bearer tok-login');
        expect(await request.json()).toEqual({ email: 'mgr@alfa.ru', employee_id: 12 });
        return HttpResponse.json({ sent: true }, { status: 202 });
      }),
      http.post('*/api/auth/invite/accept', async ({ request }) => {
        expect(request.headers.get('authorization')).toBeNull();
        expect(await request.json()).toEqual({ token: 'invite-token', password: 'manager-new-password' });
        return HttpResponse.json({ token: 'tok-manager', user: { id: 9, email: 'mgr@alfa.ru', role: 'manager', employee_id: 12 } });
      }),
    );

    const challenge = await registerCompany({
      company_name: 'ООО Альфа',
      owner_name: 'Анна',
      email: 'owner@alfa.ru',
      password: 'password123',
      no_reply_threshold: 7_200_000_000_000,
    });
    expect(challenge).toEqual(pending);
    const corrected = await resendRegistrationCode(challenge.verification_token, 'owner2@alfa.ru');
    expect(corrected.masked_email).toBe('o***2@alfa.ru');
    const registered = await confirmRegistration(corrected.verification_token, '012345');
    expect(registered.token).toBe('tok-reg');
    expect(registered.company.noReplyThresholdMinutes).toBe(120);

    const loggedIn = await loginUser({ email: 'owner@alfa.ru', password: 'password123' });
    setAuthToken(loggedIn.token);

    const me = await getMe();
    expect(me.company.noReplyThresholdMinutes).toBe(60);

    expect(await inviteManager({ email: 'mgr@alfa.ru', employee_id: 12 })).toEqual({ sent: true });
    expect(await acceptInvite('invite-token', 'manager-new-password')).toMatchObject({ token: 'tok-manager', user: { role: 'manager' } });
  });

  it('handles Telegram connect flow, disconnect, sync partial error, and account metrics', async () => {
    server.use(
      http.get('*/api/accounts/7', ({ request }) => {
        const url = new URL(request.url);
        expect(url.searchParams.get('from')).toBe('2026-11-01');
        expect(url.searchParams.get('to')).toBe('2026-11-30');
        return HttpResponse.json({
          id: 7,
          company_id: 1,
          employee_id: 2,
          phone: '+79990001122',
          username: '@mgr',
          employee_name: 'Мария',
          telegram_user_id: 555,
          status: 'active',
          last_activity_at: null,
          created_at: '2026-11-01T00:00:00Z',
          metrics: {
            messages_in: 40,
            messages_out: 35,
            active_chats: 8,
            new_contacts: 3,
            avg_response_time: 180_000_000_000,
          },
        });
      }),
      http.post('*/api/accounts/7/connect', async ({ request }) => {
        expect(await request.json()).toEqual({ mode: 'phone' });
        return HttpResponse.json({ state: 'code_required' });
      }),
      http.get('*/api/accounts/7/connect/status', () =>
        HttpResponse.json({ state: '2fa_required' }),
      ),
      http.post('*/api/accounts/7/confirm', async ({ request }) => {
        expect(await request.json()).toEqual({ password: 'cloud-password' });
        return HttpResponse.json({ state: 'active' });
      }),
      http.post('*/api/accounts/7/connect/cancel', () =>
        HttpResponse.json({ status: 'canceled' }),
      ),
      http.post('*/api/accounts/7/disconnect', () =>
        HttpResponse.json({ status: 'disconnected', telegram_logout: 'done' }),
      ),
      http.post('*/api/accounts/7/sync', () =>
        HttpResponse.json(
          { error: 'Telegram sync ended after partial progress', result: { chats_processed: 4, new_messages: 19 } },
          { status: 500 },
        ),
      ),
    );

    const details = await getAccount(1, 7, { from: '2026-11-01', to: '2026-11-30' });
    expect(details.metrics?.avgResponseSeconds).toBe(180);

    await expect(startAccountConnect(1, 7, 'phone')).resolves.toEqual({ state: 'code_required' });
    await expect(getAccountConnectStatus(1, 7)).resolves.toEqual({ state: '2fa_required' });
    await expect(confirmAccountConnect(1, 7, { password: 'cloud-password' })).resolves.toEqual({ state: 'active' });
    await expect(cancelAccountConnect(1, 7)).resolves.toEqual({ status: 'canceled' });
    await expect(disconnectAccount(1, 7)).resolves.toEqual({ status: 'disconnected', telegram_logout: 'done' });

    await expect(syncAccount(1, 7)).rejects.toMatchObject({
      payload: {
        error: 'Telegram sync ended after partial progress',
        result: { chats_processed: 4, new_messages: 19 },
      },
    });
  });

  it('waits beyond the server sync processing deadline for the partial 504 result', async () => {
    const result = { chats_processed: 4, new_messages: 19 };
    server.use(
      http.post('*/api/accounts/7/sync', () =>
        HttpResponse.json({ error: 'Telegram sync timed out', result }, { status: 504 }),
      ),
    );
    const timers = vi.spyOn(window, 'setTimeout');
    try {
      const request = syncAccount(1, 7);
      expect(timers.mock.calls.some(([, ms]) => typeof ms === 'number' && ms > 605_000)).toBe(true);
      await expect(request).rejects.toBeInstanceOf(ApiError);
      await expect(request).rejects.toMatchObject({ status: 504, isTimeout: false, payload: { result } });
    } finally {
      timers.mockRestore();
    }
  });

  it('wires company PATCH, alerts resolved archive, and server-side chats filters', async () => {
    server.use(
      http.patch('*/api/companies/1', async ({ request }) => {
        expect(await request.json()).toEqual({
          name: 'Новое имя',
          timezone: 'UTC',
          no_reply_threshold: 5_400_000_000_000,
        });
        return HttpResponse.json({
          id: 1,
          name: 'Новое имя',
          timezone: 'UTC',
          no_reply_threshold: 5_400_000_000_000,
          created_at: '2026-11-01T00:00:00Z',
        });
      }),
      http.get('*/api/alerts', ({ request }) => {
        const url = new URL(request.url);
        expect(url.searchParams.get('resolved')).toBe('true');
        expect(url.searchParams.get('type')).toBe('complaint');
        return HttpResponse.json([
          { id: 3, company_id: 1, chat_id: 9, type: 'complaint', created_at: '2026-12-01T10:00:00Z', resolved_at: '2026-12-01T12:00:00Z' },
        ]);
      }),
      http.get('*/api/chats', ({ request }) => {
        const url = new URL(request.url);
        expect(url.searchParams.get('q')).toBe('договор');
        expect(url.searchParams.get('problematic')).toBe('true');
        expect(url.searchParams.get('account_id')).toBe('4');
        return HttpResponse.json([
          {
            id: 9,
            account_id: 4,
            contact_id: 2,
            status: 'action_required',
            status_source: 'auto',
            priority: 'high',
            last_message_at: '2026-12-01T11:00:00Z',
            last_message_text: 'Пришлите договор до вечера',
            awaiting_reply_since: null,
            unread_count: 1,
          },
        ]);
      }),
    );

    const updated = await updateCompany(1, {
      name: 'Новое имя',
      timezone: 'UTC',
      no_reply_threshold: 5_400_000_000_000,
    });
    expect(updated.noReplyThresholdMinutes).toBe(90);

    const archived = await listAlerts(1, { resolved: 'true', type: 'complaint' });
    expect(archived[0].resolved_at).toBe('2026-12-01T12:00:00Z');

    const chats = await listChats(1, { query: 'договор', problematic: true, accountId: 4 });
    expect(chats[0].last_message_text).toBe('Пришлите договор до вечера');
  });
});
