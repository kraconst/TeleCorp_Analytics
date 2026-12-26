import { afterEach, describe, expect, it, vi } from 'vitest';
import { listChats } from '@/api/chats';

const rows = (first: number, length: number) => Array.from({ length }, (_, i) => ({ id: first + i }));
const response = (data: unknown) => new Response(JSON.stringify(data));

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('listChats', () => {
  it('preserves filters, order and offsets across overlapping pages until the last short page', async () => {
    const fetchPage = vi.fn()
      .mockResolvedValueOnce(response(rows(1, 100)))
      .mockResolvedValueOnce(response(rows(100, 100)))
      .mockResolvedValueOnce(response(rows(200, 2)));
    vi.stubGlobal('fetch', fetchPage);
    const result = await listChats(7, {
      employeeId: 8, accountId: 9, tags: ['vip', 'new'], excludeTags: ['old'],
      query: ' тест ', status: 'negotiation', sort: 'awaiting_reply',
    });
    expect(result).toEqual(rows(1, 201));
    expect(fetchPage).toHaveBeenCalledTimes(3);
    fetchPage.mock.calls.forEach(([path], index) => {
      expect(Object.fromEntries(new URL(path, 'http://localhost').searchParams)).toEqual({
        company_id: '7', employee_id: '8', account_id: '9', tag: 'vip,new', exclude_tag: 'old',
        q: 'тест', status: 'negotiation', sort: 'awaiting_reply', limit: '100', offset: String(index * 100),
      });
    });
  });

  it('requests a final empty page for an exact multiple', async () => {
    const fetchPage = vi.fn().mockResolvedValueOnce(response(rows(1, 100))).mockResolvedValueOnce(response([]));
    vi.stubGlobal('fetch', fetchPage);
    expect(await listChats(1)).toHaveLength(100);
    expect(fetchPage).toHaveBeenCalledTimes(2);
  });

  it.each([{ limit: 100 }, { offset: 0 }])('keeps explicit pagination %o to one request', async (filters) => {
    const fetchPage = vi.fn().mockResolvedValueOnce(response(rows(1, 100)));
    vi.stubGlobal('fetch', fetchPage);
    expect(await listChats(1, filters)).toHaveLength(100);
    expect(fetchPage).toHaveBeenCalledTimes(1);
    expect(fetchPage.mock.calls[0][0]).toBe('/api/chats?company_id=1&' + ('limit' in filters ? 'limit=100' : 'offset=0'));
  });

  it('rejects a repeated full page instead of looping', async () => {
    const fetchPage = vi.fn().mockResolvedValueOnce(response(rows(1, 100))).mockResolvedValueOnce(response(rows(1, 100)));
    vi.stubGlobal('fetch', fetchPage);
    await expect(listChats(1)).rejects.toThrow('повторил страницу');
    expect(fetchPage).toHaveBeenCalledTimes(2);
  });

  it('rejects the whole result on a later error', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(response(rows(1, 100)))
      .mockResolvedValueOnce(new Response('', { status: 403 })));
    await expect(listChats(1)).rejects.toMatchObject({ status: 403 });
  });

  it('does not start another page after cancellation', async () => {
    const controller = new AbortController();
    const fetchPage = vi.fn(async () => {
      controller.abort();
      return response(rows(1, 100));
    });
    vi.stubGlobal('fetch', fetchPage);
    await expect(listChats(1, {}, controller.signal)).rejects.toThrow();
    expect(fetchPage).toHaveBeenCalledTimes(1);
  });
});
