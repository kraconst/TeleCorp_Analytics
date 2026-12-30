import { http, HttpResponse } from 'msw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { acceptInvite, confirmRegistration, inviteManager, loginUser, registerCompany, resendRegistrationCode } from '@/api/auth';
import { setAuthToken, setUnauthorizedHandler } from '@/api/client';
import { server } from './server';

const invalid = 'email verification is invalid or expired';
const credentials = { email: 'owner@example.test', password: 'sample-password' };
const register = () => registerCompany({ ...credentials, company_name: 'QA', owner_name: 'Owner' });
const invite = () => inviteManager({ email: 'employee@example.test', employee_id: 4 });
const resend = () => resendRegistrationCode('challenge');
const accept = () => acceptInvite('invitation', credentials.password);

describe('email verification messages', () => {
  afterEach(() => setUnauthorizedHandler(null));

  it.each<[() => Promise<unknown>, number, string, string]>([
    [register, 503, 'email verification unavailable', 'Подтверждение email'],
    [register, 409, 'resource conflict', 'перейдите ко входу'],
    [resend, 429, 'try sending email again later', 'раз в минуту'],
    [resend, 400, invalid, 'Начать заново'],
    [resend, 400, 'validation error', 'новый email'],
    [() => confirmRegistration('challenge', '123456'), 400, invalid, 'Код неверный'],
    [accept, 400, invalid, 'новое приглашение'],
    [accept, 400, 'validation error', 'пароль'],
    [invite, 409, 'resource conflict', 'доступ сотрудника'],
    [invite, 503, 'email verification unavailable', 'письмо с приглашением'],
    [invite, 500, 'internal details', 'Повторите попытку позже'],
  ])('localizes %s response %i (%s) without losing API metadata', async (request, status, error, text) => {
    server.use(http.post('*/api/*', () => HttpResponse.json({ error }, { status })));
    await expect(request()).rejects.toMatchObject({
      name: 'ApiError', status, payload: { error }, message: expect.stringContaining(text),
    });
  });

  it('keeps the authenticated 401 handler isolated from failed sign-in', async () => {
    const unauthorized = vi.fn();
    setUnauthorizedHandler(unauthorized);
    setAuthToken('synthetic-owner');
    server.use(http.post('*/api/*', () => HttpResponse.json({ error: 'unauthorized' }, { status: 401 })));
    await expect(loginUser(credentials)).rejects.toMatchObject({ status: 401, message: 'Неверный email или пароль.' });
    expect(unauthorized).not.toHaveBeenCalled();
    await expect(invite()).rejects.toMatchObject({ status: 401, message: 'Сессия завершена. Войдите заново.' });
    expect(unauthorized).toHaveBeenCalledTimes(1);
  });
});
