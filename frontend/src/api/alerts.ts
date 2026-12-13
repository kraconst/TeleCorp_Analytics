import { apiRequest, withCompany } from './client';
import type { Alert, AlertResolvedFilter, AlertType } from '@/types/api';

export interface AlertQueryFilters {
  resolved?: AlertResolvedFilter;
  type?: AlertType;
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
    }),
    { signal },
  ).then((data) => data ?? []);

export const resolveAlert = (companyId: number, alertId: number, signal?: AbortSignal) =>
  apiRequest<{ status: string }>(withCompany(`/alerts/${alertId}/resolve`, companyId), {
    method: 'POST',
    signal,
  });
