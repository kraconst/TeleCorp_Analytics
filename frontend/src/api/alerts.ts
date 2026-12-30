import { ApiError, apiRequest, withCompany } from './client';
import type { Alert, AlertResolvedFilter, AlertRule, AlertType } from '@/types/api';
import type { DevSession } from '@/context/DevSessionContext';

// GET /alerts scopes every type to the employee. The current page of /chats
// supplies display names only and may not contain the alert's conversation.
export function isVisibleAlert(alert: Alert, session: DevSession): boolean {
  return alert.company_id === session.companyId
    && (session.role === 'owner' || (Boolean(session.employeeId) && alert.type !== 'personal_chat'));
}

export interface AlertQueryFilters {
  resolved?: AlertResolvedFilter;
  type?: AlertType;
  ruleId?: number;
}

export const listAlerts = (
  companyId: number,
  filters: AlertQueryFilters = {},
  signal?: AbortSignal,
) =>
  apiRequest<Alert[]>(
    withCompany('/alerts', companyId, {
      resolved: filters.resolved,
      type: filters.type,
      rule_id: filters.ruleId,
    }),
    { signal },
  ).then((data) => data ?? []);

export const resolveAlert = (companyId: number, alertId: number, signal?: AbortSignal) =>
  apiRequest<{ status: string }>(withCompany(`/alerts/${alertId}/resolve`, companyId), {
    method: 'POST',
    signal,
  });

export type AlertRuleFields = Pick<AlertRule, 'name' | 'condition' | 'is_active'>;

export async function listAlertRules(companyId: number, signal?: AbortSignal) {
  try {
    return (await apiRequest<AlertRule[] | null>(withCompany('/alert-rules', companyId), { signal })) ?? [];
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) {
      throw new ApiError(404, 'Настройка правил пока недоступна на сервере.');
    }
    throw error;
  }
}

export const createAlertRule = (companyId: number, body: AlertRuleFields) =>
  apiRequest<AlertRule>(withCompany('/alert-rules', companyId), { method: 'POST', body });

export const updateAlertRule = (companyId: number, ruleId: number, body: Partial<AlertRuleFields>) =>
  apiRequest<AlertRule>(withCompany(`/alert-rules/${ruleId}`, companyId), { method: 'PATCH', body });

export const deleteAlertRule = (companyId: number, ruleId: number) =>
  apiRequest<{ status: 'deleted' }>(withCompany(`/alert-rules/${ruleId}`, companyId), { method: 'DELETE' });
