import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ASSISTANT_HISTORY_STORAGE_KEY,
  MAX_STORED_CHARS,
  MAX_HISTORY_SOURCES,
  MAX_STORED_EXCHANGES,
  assistantOwnerKey,
  clearAssistantHistory,
  excludePersonalChatFromHistory,
  limitExchanges,
  loadAssistantHistory,
  saveAssistantHistory,
  toAssistantTurns,
  type AssistantExchange,
} from '@/features/assistant/history';

const OWNER = 'user:1:7';

function exchange(id: number, overrides: Partial<AssistantExchange> = {}): AssistantExchange {
  return {
    id,
    question: `Вопрос ${id}`,
    answer: `Ответ ${id}`,
    chats: [{ id: 42, contact_name: 'Марина', status: 'unhappy', reason: 'Просила скидку', url: '/chats?view=split&chat_id=42' }],
    degraded: false,
    history_truncated: false,
    ...overrides,
  };
}

const stored = () => sessionStorage.getItem(ASSISTANT_HISTORY_STORAGE_KEY);

describe('assistant history', () => {
  beforeEach(() => sessionStorage.clear());

  it('stops replaying an answer about a newly private chat and its follow-ups', () => {
    const earlier = exchange(0, { chats: [] });
    saveAssistantHistory('test', [earlier, exchange(1), exchange(2, { chats: [] })]);
    excludePersonalChatFromHistory('test', 66);
    expect(loadAssistantHistory('test')).toHaveLength(3);
    excludePersonalChatFromHistory('test', 42);
    expect(loadAssistantHistory('test')).toEqual([earlier]);
  });

  it('separates users, companies and dev sessions', () => {
    const user = { id: 7, company_id: 1, email: 'a@example.invalid', role: 'manager' as const, employee_id: 2, created_at: '' };
    const keys = [
      assistantOwnerKey(user, 1),
      assistantOwnerKey({ ...user, id: 8 }, 1),
      assistantOwnerKey({ ...user, company_id: 2 }, 2),
      assistantOwnerKey(null, 1),
      assistantOwnerKey(null, 2),
    ];
    expect(new Set(keys).size).toBe(keys.length);
  });

  it('restores saved exchanges with cards in the same order', () => {
    saveAssistantHistory(OWNER, [exchange(3), exchange(4)]);
    expect(loadAssistantHistory(OWNER)).toEqual([
      exchange(3, { id: 0 }),
      exchange(4, { id: 1 }),
    ]);
  });

  it('deletes the history of another owner', () => {
    saveAssistantHistory(OWNER, [exchange(0)]);
    expect(loadAssistantHistory('user:1:8')).toEqual([]);
    expect(stored()).toBeNull();
  });

  const valid = { version: 2, owner: OWNER, exchanges: [exchange(0)] };
  const card = exchange(0).chats[0];
  it('resets all dependent replies when unique sources exceed the access-check limit', () => {
    const ids = Array.from({ length: MAX_HISTORY_SOURCES }, (_, i) => i + 1);
    const first = exchange(0, { inheritedChatIds: ids });
    const followUp = exchange(1, { chats: [] });
    expect(limitExchanges([first, followUp])).toEqual([first, followUp]);
    const overflow = [first, exchange(2, { chats: [{ ...card, id: ids.length + 1 }] }), followUp];
    expect(limitExchanges(overflow)).toEqual([]);
    sessionStorage.setItem(ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify({ ...valid, exchanges: overflow }));
    expect(loadAssistantHistory(OWNER)).toEqual([]);
    expect(stored()).toBeNull();
  });

  it.each([
    ['invalid JSON', '{'],
    ['null', 'null'],
    ['legacy history without complete sources', JSON.stringify({ ...valid, version: 1 })],
    ['invalid inherited ids', JSON.stringify({ ...valid, exchanges: [exchange(0, { inheritedChatIds: [1.5] })] })],
    ['no exchanges', JSON.stringify({ ...valid, exchanges: undefined })],
    ['a null exchange', JSON.stringify({ ...valid, exchanges: [null] })],
    ['a non-string answer', JSON.stringify({ ...valid, exchanges: [{ ...exchange(0), answer: 1 }] })],
    ['a missing flag', JSON.stringify({ ...valid, exchanges: [{ ...exchange(0), degraded: undefined }] })],
    ['null chats', JSON.stringify({ ...valid, exchanges: [{ ...exchange(0), chats: null }] })],
    ['a string card id', JSON.stringify({ ...valid, exchanges: [{ ...exchange(0), chats: [{ ...card, id: '1&x=1' }] }] })],
    ['one broken exchange of two', JSON.stringify({ ...valid, exchanges: [exchange(0), {}] })],
  ])('deletes broken data: %s', (_name, raw) => {
    sessionStorage.setItem(ASSISTANT_HISTORY_STORAGE_KEY, raw);
    expect(loadAssistantHistory(OWNER)).toEqual([]);
    expect(stored()).toBeNull();
  });

  it('keeps only the newest exchanges within the count limit', () => {
    const all = Array.from({ length: MAX_STORED_EXCHANGES + 5 }, (_, id) => exchange(id));
    const kept = limitExchanges(all);
    expect(kept).toHaveLength(MAX_STORED_EXCHANGES);
    expect(kept[0].id).toBe(5);
    expect(kept.at(-1)?.id).toBe(MAX_STORED_EXCHANGES + 4);
  });

  it('limits the total text but always keeps the newest exchange', () => {
    const long = 'а'.repeat(MAX_STORED_CHARS / 2);
    expect(limitExchanges([exchange(0, { answer: long }), exchange(1, { answer: long }), exchange(2)]).map(({ id }) => id)).toEqual([1, 2]);
    expect(limitExchanges([exchange(0), exchange(1, { answer: long.repeat(3) })]).map(({ id }) => id)).toEqual([1]);
  });

  it('keeps dependencies on evicted chats across repeated truncation and reload', () => {
    const followUp = exchange(1, { chats: [], answer: 'а'.repeat(MAX_STORED_CHARS) });
    const kept = limitExchanges([...limitExchanges([exchange(0), followUp]), exchange(2, { chats: [] })]);
    expect(kept).toHaveLength(1);
    expect(kept[0].chats).toEqual([]);
    saveAssistantHistory(OWNER, kept);
    expect(loadAssistantHistory(OWNER)[0].inheritedChatIds).toEqual([42]);
    excludePersonalChatFromHistory(OWNER, 42);
    expect(stored()).toBeNull();
  });

  it('builds turns oldest first, starting with the user, with role and content only', () => {
    expect(toAssistantTurns([exchange(0), exchange(1, { answer: ' ' }), exchange(2)])).toEqual([
      { role: 'user', content: 'Вопрос 0' },
      { role: 'assistant', content: 'Ответ 0' },
      { role: 'user', content: 'Вопрос 2' },
      { role: 'assistant', content: 'Ответ 2' },
    ]);
  });

  it('does not throw when the storage is unavailable', () => {
    const fail = () => {
      throw new DOMException('blocked', 'SecurityError');
    };
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(fail);
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(fail);
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(fail);
    expect(loadAssistantHistory(OWNER)).toEqual([]);
    expect(() => saveAssistantHistory(OWNER, [exchange(0)])).not.toThrow();
    expect(() => clearAssistantHistory()).not.toThrow();
  });
});
