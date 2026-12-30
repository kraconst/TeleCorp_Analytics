import { apiRequest, withCompany } from './client';
import { adaptAccountRating, adaptDashboard } from './adapters';
import type {
  AccountRating,
  AccountRatingRaw,
  DashboardStats,
  DashboardStatsRaw,
  DateRange,
} from '@/types/api';

export async function getDashboard(
  companyId: number,
  range: DateRange,
  signal?: AbortSignal,
): Promise<DashboardStats> {
  const raw = await apiRequest<DashboardStatsRaw>(
    withCompany('/analytics/dashboard', companyId, { from: range.from, to: range.to }),
    { signal },
  );
  return adaptDashboard(raw);
}

export async function getAccountRatings(
  companyId: number,
  range: DateRange,
  signal?: AbortSignal,
): Promise<AccountRating[]> {
  const raw = await apiRequest<AccountRatingRaw[]>(
    withCompany('/analytics/accounts', companyId, { from: range.from, to: range.to }),
    { signal },
  );
  return (raw ?? []).map(adaptAccountRating);
}

export interface AssignmentMetrics {
  account_id: number;
  employee_id: number;
  employee_name: string;
  from_time: string;
  to_time: string | null;
  messages_in: number;
  messages_out: number;
  active_chats: number;
  new_contacts: number;
  response_count: number;
  avg_response_seconds: number;
}

export async function getAssignmentMetrics(
  companyId: number,
  accountId: number,
  range: DateRange,
  signal?: AbortSignal,
): Promise<AssignmentMetrics[]> {
  const data = await apiRequest<{ assignments?: AssignmentMetrics[] }>(
    withCompany('/analytics/metrics/query', companyId),
    {
      method: 'POST',
      body: {
        ...range,
        metric: 'total_messages',
        group_by: 'employee',
        filters: { account_ids: [accountId] },
      },
      signal,
    },
  );
  return data.assignments ?? [];
}
