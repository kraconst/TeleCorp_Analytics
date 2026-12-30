import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { expect, it, vi } from 'vitest';
import { queryKeys } from '@/api/queryKeys';
import { AlertRulesDialog } from '@/features/alerts/AlertRulesDialog';
import { AlertRuleForm } from '@/features/alerts/AlertRuleForm';
import { AlertRulesSetup } from '@/features/onboarding/AlertRulesSetup';
import { server } from './server';

it('refetches the rule list in the dialog immediately after onboarding receives 404', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 15_000 } } });
  const rules = [{ id: 1, name: 'Проверка', condition: 'Описание', is_active: true }];
  let requests = 0;
  server.use(http.get('*/api/alert-rules', () => ++requests === 1
    ? HttpResponse.json({ error: 'route not found' }, { status: 404 })
    : HttpResponse.json(rules)));
  const view = render(
    <QueryClientProvider client={client}>
      <AlertRulesSetup companyId={7} onNext={vi.fn()} continueDisabled={false} />
    </QueryClientProvider>,
  );
  expect(await screen.findByText('Настройка правил пока недоступна на сервере.')).toBeVisible();
  expect(client.getQueryData(queryKeys.alertRules(7))).toBeUndefined();
  view.rerender(<QueryClientProvider client={client}><AlertRulesDialog companyId={7} /></QueryClientProvider>);
  fireEvent.click(screen.getByRole('button', { name: 'Правила алертов' }));
  expect(await screen.findByText('Проверка')).toBeVisible();
  expect(requests).toBe(2);
  expect(client.getQueryData(queryKeys.alertRules(7))).toEqual(rules);
});

it('normalizes an empty successful response to a list', async () => {
  const client = new QueryClient();
  server.use(http.get('*/api/alert-rules', () => HttpResponse.json(null)));
  render(
    <QueryClientProvider client={client}>
      <AlertRulesSetup companyId={7} onNext={vi.fn()} continueDisabled={false} />
    </QueryClientProvider>,
  );
  expect(await screen.findByRole('button', { name: 'Добавить готовые правила' })).toBeEnabled();
  expect(client.getQueryData(queryKeys.alertRules(7))).toEqual([]);
});

it.each([true, false])('counts Unicode characters after trimming in the rule form (setup %s)', (setup) => {
  const save = vi.fn();
  render(<AlertRuleForm setup={setup} onSave={save} pending={false} />);
  const [title, condition] = screen.getAllByRole('textbox');
  const button = screen.getByRole('button', { name: 'Создать правило' });
  const fill = (element: HTMLElement, value: string) => fireEvent.change(element, { target: { value } });
  expect(title).not.toHaveAttribute('maxlength');
  expect(condition).not.toHaveAttribute('maxlength');
  fill(title, '🔔'.repeat(81));
  fill(condition, '🚀'.repeat(5));
  expect(button).toBeDisabled();
  fill(title, '  ' + '🔔'.repeat(80) + '  ');
  expect(button).toBeEnabled();
  fill(condition, '  ' + '🚀'.repeat(4) + '  ');
  expect(button).toBeDisabled();
  fill(condition, '🚀'.repeat(501));
  expect(button).toBeDisabled();
  fill(condition, '  ' + '🚀'.repeat(500) + '  ');
  fireEvent.click(button);
  expect(save).toHaveBeenCalledWith({ name: '🔔'.repeat(80), condition: '🚀'.repeat(500), is_active: true });
});
