import { expect, test } from '@playwright/test';

test('owner manages tags, applies them to chats and filters both views', async ({ page }) => {
  const tags: { id: number; name: string; slug: string; color: string }[] = [];
  const assigned = new Set<number>();
  const contacts = [
    { id: 1, company_id: 1, name: 'Алексей', username: 'alexey' },
    { id: 2, company_id: 1, name: 'Марина', username: 'marina' },
  ];
  const chats = contacts.map((contact) => ({
    id: contact.id, account_id: 1, contact_id: contact.id, status: 'new_lead', status_source: 'auto',
    priority: 'normal', last_message_at: '2026-12-01T10:00:00Z', awaiting_reply_since: null, unread_count: 0,
  }));

  await page.route('**/api/**', (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, '');
    const method = request.method();
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    if (path === '/tags' && method === 'GET') return respond(tags);
    if (path === '/tags' && method === 'POST') {
      const body = request.postDataJSON() as { name: string; color: string };
      const tag = { id: tags.length + 1, slug: body.name.toLowerCase(), ...body };
      tags.push(tag);
      return respond(tag, 201);
    }
    if (path === '/tags/1' && method === 'PATCH') {
      Object.assign(tags[0], request.postDataJSON());
      return respond(tags[0]);
    }
    if (path === '/tags/2' && method === 'DELETE') return respond({ error: 'resource conflict' }, 409);
    if (path === '/tags/1' && method === 'DELETE') {
      tags.splice(0, 1);
      assigned.delete(1);
      return respond({ status: 'deleted' });
    }
    const link = path.match(/^\/chats\/1\/tags\/(\d+)$/);
    if (link && (method === 'PUT' || method === 'DELETE')) {
      const id = Number(link[1]);
      if (method === 'PUT') assigned.add(id);
      else assigned.delete(id);
      return respond({ status: method === 'PUT' ? 'attached' : 'detached' });
    }
    const active = tags.filter((tag) => assigned.has(tag.id));
    if (path === '/chats') {
      const required = url.searchParams.get('tag')?.split(',') ?? [];
      const excluded = url.searchParams.get('exclude_tag')?.split(',') ?? [];
      return respond(chats.map((chat) => ({ ...chat, tags: chat.id === 1 ? active : [] })).filter((chat) =>
        required.every((slug) => chat.tags.some((tag) => tag.slug === slug))
        && excluded.every((slug) => !chat.tags.some((tag) => tag.slug === slug)),
      ));
    }
    if (path === '/chats/1') return respond({ ...chats[0], contact: contacts[0], tags: active });
    if (path === '/chats/2') return respond({ ...chats[1], contact: contacts[1], tags: [] });
    if (path === '/contacts') return respond(contacts);
    if (path === '/accounts' || path === '/employees' || path.endsWith('/messages')) return respond([]);
    if (path === '/companies/1') return respond({ id: 1, name: 'Компания', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 });
    return respond({ error: 'Endpoint unavailable in test' }, 404);
  });

  await page.goto('/chats?chat_id=1');
  await page.getByRole('button', { name: 'Справочник тегов' }).click();
  const catalog = page.getByRole('dialog', { name: 'Справочник тегов' });
  await catalog.getByLabel('Название тега', { exact: true }).fill('VIP');
  await catalog.getByLabel('Цвет тега').selectOption('blue');
  await catalog.getByRole('button', { name: 'Создать тег' }).click();
  await expect(catalog.getByText('VIP', { exact: true })).toBeVisible();
  await catalog.getByRole('button', { name: 'Переименовать тег «VIP»' }).click();
  await catalog.getByLabel('Новое название тега', { exact: true }).fill('Личный чат');
  await expect(catalog.getByRole('alert')).toContainText('системным тегом');
  await expect(catalog.getByRole('button', { name: 'Сохранить тег' })).toBeDisabled();
  const catalogRow = catalog.getByRole('listitem').filter({ hasText: 'VIP' });
  await catalogRow.getByLabel('Новое название тега', { exact: true }).fill('Приоритет');
  await catalog.getByRole('button', { name: 'Сохранить тег' }).click();
  await expect(catalog.getByText('Приоритет', { exact: true })).toBeVisible();
  await catalog.getByRole('button', { name: 'Закрыть' }).click();

  const editor = page.getByRole('region', { name: 'Теги чата' });
  await editor.getByRole('button', { name: 'Добавить тег' }).click();
  await editor.getByLabel('Назначить тег').selectOption({ label: 'Приоритет' });
  await expect(editor.getByRole('button', { name: 'Снять тег «Приоритет»' })).toBeVisible();
  const list = page.getByRole('region', { name: 'Список чатов' });
  await expect(list.getByRole('button', { name: /Алексей/ }).getByText('Приоритет')).toBeVisible();

  await page.getByRole('button', { name: 'По тегам' }).click();
  const filters = page.getByRole('dialog', { name: 'Фильтр по тегам' });
  await filters.getByLabel('Приоритет').selectOption('include');
  await filters.getByRole('button', { name: 'Готово' }).click();
  await expect(page).toHaveURL(/tag=vip/);
  await expect(page.getByText('1 чат', { exact: true })).toBeVisible();
  await expect(list.getByRole('button', { name: /Марина/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'Канбан' }).click();
  const kanban = page.getByRole('region', { name: 'Канбан чатов' });
  await expect(kanban.getByText('Приоритет', { exact: true })).toBeVisible();
  await expect(kanban.getByText('Марина', { exact: true })).toHaveCount(0);

  await page.getByRole('button', { name: /^По тегам/ }).click();
  await filters.getByLabel('Приоритет').selectOption('exclude');
  await filters.getByRole('button', { name: 'Готово' }).click();
  await expect(page).toHaveURL(/exclude_tag=vip/);
  await expect(kanban.getByText('Марина', { exact: true })).toBeVisible();
  await expect(kanban.getByText('Алексей', { exact: true })).toHaveCount(0);

  await page.getByRole('button', { name: 'Сбросить', exact: true }).click();
  await page.getByRole('button', { name: 'Список', exact: true }).click();
  await list.getByRole('button', { name: /Алексей/ }).click();
  await editor.getByRole('button', { name: 'Снять тег «Приоритет»' }).click();
  await expect(list.getByRole('button', { name: /Алексей/ }).getByText('Приоритет')).toHaveCount(0);
  await page.getByRole('button', { name: /^По тегам/ }).click();
  await filters.getByLabel('Приоритет').selectOption('include');
  await filters.getByRole('button', { name: 'Готово' }).click();
  await expect(page).toHaveURL(/tag=vip/);
  await page.getByRole('button', { name: 'Справочник тегов' }).click();
  await catalog.getByRole('button', { name: 'Удалить тег «Приоритет»' }).click();
  await catalog.getByRole('button', { name: 'Удалить тег', exact: true }).click();
  await expect(catalog.getByText('Приоритет', { exact: true })).toHaveCount(0);
  await catalog.getByRole('button', { name: 'Закрыть' }).click();
  await expect(page).not.toHaveURL(/tag=vip/);
  await expect(page.getByText('2 чата', { exact: true })).toBeVisible();

  tags.push({ id: 2, name: 'Личный чат', slug: 'личный-чат', color: 'red' });
  await page.reload();
  await page.getByRole('button', { name: 'Справочник тегов' }).click();
  const remove = catalog.getByRole('button', { name: 'Удалить тег «Личный чат»' });
  await remove.click();
  await expect(catalog.getByText(/нет подтверждённых личных чатов/)).toBeVisible();
  await catalog.getByRole('button', { name: 'Удалить тег', exact: true }).click();
  await expect(catalog.getByText(/Тег защищает личные чаты/)).toBeVisible();
  await expect(remove).toBeVisible();
});
