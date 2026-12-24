import { expect, test, type Page } from '@playwright/test';

async function mockAutoTags(page: Page) {
  const tags = [
    { id: 1, name: 'Оплата', slug: 'оплата', color: 'blue', source: 'auto', state: 'active' },
    { id: 2, name: 'Личный чат', slug: 'личный-чат', color: 'slate', source: 'auto', state: 'suggested' },
  ];
  const contact = { id: 1, company_id: 1, name: 'Синтетический контакт' };
  const chat = {
    id: 1, account_id: 1, contact_id: 1, status: 'new_lead', status_source: 'auto',
    priority: 'normal', last_message_at: '2026-12-01T10:00:00Z', awaiting_reply_since: null, unread_count: 0,
  };
  let personalState: 'suggested' | 'active' | 'dismissed' = 'suggested';

  await page.route('**/api/**', (route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/api/, '');
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    const visibleTags = tags
      .filter((tag) => personalState !== 'dismissed' || tag.id !== 2)
      .map((tag) => tag.id === 2 && personalState === 'active' ? { ...tag, source: 'manual', state: 'active' } : tag);
    if (path === '/chats') return respond([{ ...chat, tags: visibleTags }]);
    if (path === '/chats/1') return respond({ ...chat, contact, tags: visibleTags });
    if (path === '/chats/1/analytics') return respond({
      chat_id: 1, total_messages: 1, messages_in: personalState === 'active' ? 0 : 1, messages_out: 0,
      media_messages: 0, response_count: 0, unanswered_messages: 0, daily_activity: [],
    });
    if (path === '/chats/1/messages') return respond([{
      id: 1, chat_id: 1, telegram_message_id: 1, direction: 'in', text: 'Хранимая история переписки',
      media_type: null, sent_at: '2026-12-01T10:00:00Z',
    }]);
    if (path === '/chats/1/tags/2' && route.request().method() === 'DELETE') {
      personalState = 'dismissed';
      return respond({ status: 'detached' });
    }
    if (path === '/chats/1/tags/2' && route.request().method() === 'PUT') {
      personalState = 'active';
      return respond({ status: 'attached' });
    }
    if (path === '/contacts') return respond([contact]);
    if (path === '/accounts' || path === '/employees' || path.endsWith('/messages')) return respond([]);
    if (path === '/companies/1') return respond({ id: 1, name: 'Компания', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 });
    return respond({ error: 'Not found' }, 404);
  });
}

test('chat shows AI tags and a personal suggestion can be dismissed', async ({ page }) => {
  await mockAutoTags(page);

  await page.goto('/chats?chat_id=1');
  const list = page.getByRole('region', { name: 'Список чатов' });
  const editor = page.getByRole('region', { name: 'Теги чата' });
  await expect(list.getByText('Личный чат', { exact: true })).toBeVisible();
  await expect(editor.getByText('AI', { exact: true })).toBeVisible();
  await expect(editor.getByText('Предложение AI', { exact: true })).toBeVisible();
  await editor.getByRole('button', { name: 'Отклонить предложение «Личный чат»' }).click();
  await expect(editor.getByText('Предложение AI')).toHaveCount(0);
  await expect(list.getByText('Личный чат', { exact: true })).toHaveCount(0);
  await expect(list.getByText('Оплата', { exact: true })).toBeVisible();
});

test('confirming personal chat hides work analysis and removing tag restores it', async ({ page }) => {
  await mockAutoTags(page);
  await page.goto('/chats?chat_id=1');
  const list = page.getByRole('region', { name: 'Список чатов' });
  const editor = page.getByRole('region', { name: 'Теги чата' });
  await expect(page.getByRole('tab', { name: 'Саммари' })).toBeVisible();
  await editor.getByRole('button', { name: 'Подтвердить тег «Личный чат»' }).click();
  await expect(editor.getByText('Предложение AI')).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Саммари' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Контакт', exact: true })).toBeVisible();
  await expect(list.getByText('Синтетический контакт', { exact: true })).toBeVisible();
  await expect(page.getByText('Хранимая история переписки', { exact: true })).toBeVisible();

  await editor.getByRole('button', { name: 'Снять тег «Личный чат»' }).click();
  await expect(page.getByRole('tab', { name: 'Саммари' })).toBeVisible();
  await expect(list.getByText('Личный чат', { exact: true })).toHaveCount(0);
});
