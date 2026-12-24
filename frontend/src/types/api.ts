export type UserRole = 'owner' | 'manager' | 'analyst';
export type ActiveUserRole = Exclude<UserRole, 'analyst'>;
export type AccountStatus = 'connecting' | 'active' | 'disconnected' | 'banned';
export type ChatStatus =
  | 'new_lead'
  | 'negotiation'
  | 'waiting_reply'
  | 'interested'
  | 'unhappy'
  | 'lost'
  | 'action_required';
export type StatusSource = 'auto' | 'manual';
export type ChatPriority = 'low' | 'normal' | 'high';
export type RiskLevel = 'low' | 'medium' | 'high';
export type AlertType = 'no_reply' | 'complaint' | 'refusal' | 'negative' | 'urgent' | 'custom' | 'personal_chat';
export type MessageDirection = 'in' | 'out';
export type MediaType = 'photo' | 'document' | 'voice';

export interface Account {
  id: number;
  company_id: number;
  employee_id: number;
  phone: string;
  username: string;
  employee_name: string;
  telegram_user_id: number;
  status: AccountStatus;
  last_activity_at: string | null;
  created_at: string;
}

export interface Employee {
  id: number;
  company_id: number;
  name: string;
  position: string;
  is_active: boolean;
}

export interface Contact {
  id: number;
  company_id: number;
  telegram_user_id: number;
  name: string;
  username: string;
}

export type TagColor = 'slate' | 'blue' | 'emerald' | 'amber' | 'red' | 'violet' | 'orange';

export interface ChatTag {
  id: number;
  company_id: number;
  name: string;
  slug: string;
  color: TagColor;
  created_at: string;
  source?: 'manual' | 'auto';
  state?: 'active' | 'suggested';
}

export interface Chat {
  id: number;
  account_id: number;
  contact_id: number;
  status: ChatStatus;
  status_source: StatusSource;
  priority: ChatPriority;
  last_message_at: string;
  last_message_text?: string;
  awaiting_reply_since: string | null;
  unread_count: number;
  tags?: ChatTag[];
}

export interface ChatSummary {
  chat_id: number;
  topic: string;
  agreements: string;
  next_step: string;
  open_questions: string;
  risk: RiskLevel;
  last_message_id: number;
  generated_at: string;
}

export interface ChatDetails extends Chat {
  contact?: Contact;
  summary?: ChatSummary;
}

export interface Message {
  id: number;
  chat_id: number;
  telegram_message_id: number;
  direction: MessageDirection;
  text: string;
  media_type: MediaType | null;
  sent_at: string;
}

export interface ChatDailyActivity {
  day: string;
  messages_in: number;
  messages_out: number;
}

export interface ChatAnalytics {
  chat_id: number;
  total_messages: number;
  messages_in: number;
  messages_out: number;
  media_messages: number;
  response_count: number;
  avg_response_seconds: number | null;
  max_response_seconds: number | null;
  unanswered_messages: number;
  awaiting_reply_since: string | null;
  first_message_at: string | null;
  last_message_at: string | null;
  daily_activity: ChatDailyActivity[];
}

export interface DashboardStatsRaw {
  messages_in: number;
  messages_out: number;
  active_chats: number;
  new_contacts: number;
  avg_response_time: number;
  unanswered_chats: number;
}

export interface DashboardStats extends Omit<DashboardStatsRaw, 'avg_response_time'> {
  avgResponseSeconds: number;
}

export interface AccountRatingRaw {
  account_id: number;
  username: string;
  employee_name: string;
  messages_in: number;
  messages_out: number;
  total_messages: number;
  active_chats: number;
  new_contacts: number;
  avg_response_time: number;
}

export interface AccountRating extends Omit<AccountRatingRaw, 'avg_response_time'> {
  avgResponseSeconds: number;
}

export interface Alert {
  id: number;
  company_id: number;
  chat_id: number;
  type: AlertType;
  created_at: string;
  resolved_at: string | null;
  rule_id?: number;
  rule_name?: string;
  rule_condition?: string;
}

export interface AlertRule {
  id: number;
  company_id: number;
  name: string;
  condition: string;
  is_active: boolean;
  created_at: string;
  updated_at: string;
}

export interface CompanyRaw {
  id: number;
  name: string;
  timezone: string;
  no_reply_threshold: number;
  max_tags_per_company?: number;
  max_tags_per_chat?: number;
  created_at: string;
}

export interface Company extends Omit<CompanyRaw, 'no_reply_threshold'> {
  noReplyThresholdMinutes: number;
}

export interface ChatListItem extends Chat {
  contact: Contact | null;
  account: Account | null;
  employee: Employee | null;
}

export interface ChatFilters {
  status?: ChatStatus;
  employeeId?: number;
  accountId?: number;
  query?: string;
  unanswered?: boolean;
  problematic?: boolean;
  tags?: string[];
  excludeTags?: string[];
  from?: string;
  to?: string;
  priority?: ChatPriority;
  noReplyThresholdMinutes?: number;
}

export interface DateRange {
  from: string;
  to: string;
}

export interface ApiRequestOptions extends Omit<RequestInit, 'body'> {
  body?: unknown;
  timeoutMs?: number;
  skipAuth?: boolean;
}

export interface AuthUser {
  id: number;
  company_id: number;
  email: string;
  role: ActiveUserRole;
  employee_id: number | null;
  created_at: string;
}

export interface AuthLoginResponse {
  token: string;
  user: AuthUser;
}

export interface AuthRegisterResponse {
  token: string;
  user: AuthUser;
  company: CompanyRaw;
}

export interface MeResponse {
  user: AuthUser;
  company: CompanyRaw;
}

export interface InviteManagerRequest {
  email: string;
  employee_id: number;
}

export interface InviteManagerResponse {
  sent: boolean;
}

export interface CompanyPatch {
  name?: string;
  timezone?: string;
  no_reply_threshold?: number;
  max_tags_per_company?: number;
  max_tags_per_chat?: number;
}

export type AlertResolvedFilter = 'false' | 'true' | 'all';

export type ConnectMode = 'qr' | 'phone';

export type ConnectStateName =
  | 'idle'
  | 'waiting_qr'
  | 'code_required'
  | '2fa_required'
  | 'active'
  | 'error'
  | 'canceled';

export type ConnectErrorCode =
  | 'timeout'
  | 'profile_mismatch'
  | 'account_changed'
  | 'phone_code_expired'
  | 'too_many_attempts'
  | 'flood_wait'
  | 'telegram_unavailable'
  | 'internal';

export interface ConnectState {
  state: ConnectStateName;
  qr_url?: string;
  expires_at?: string;
  error?: ConnectErrorCode | string;
  retry_after?: number;
}

export type TelegramLogoutResult = 'done' | 'failed' | 'skipped';

export interface DisconnectResult {
  status: string;
  telegram_logout: TelegramLogoutResult;
}

export interface SyncResult {
  chats_processed: number;
  new_messages: number;
  notifications_dropped?: number;
}

export interface AccountMetricsRaw {
  messages_in: number;
  messages_out: number;
  active_chats: number;
  new_contacts: number;
  avg_response_time: number;
}

export interface AccountMetrics extends Omit<AccountMetricsRaw, 'avg_response_time'> {
  avgResponseSeconds: number;
}

export interface AccountDetailsRaw extends Account {
  metrics?: AccountMetricsRaw;
}

export interface AccountDetails extends Account {
  metrics?: AccountMetrics;
}

export interface AssistantTurn {
  role: 'user' | 'assistant';
  content: string;
}

export interface AssistantQueryRequest {
  question: string;
  history?: AssistantTurn[];
}

export interface AssistantChatCard {
  id: number;
  contact_name: string;
  status: ChatStatus;
  reason: string;
  url: string;
}

export interface AssistantAnswer {
  answer: string;
  chats: AssistantChatCard[];
  tools_used: string[];
  degraded: boolean;
  history_truncated: boolean;
}

export interface ApiToken {
  id: number;
  name: string;
  user_id: number;
  expires_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
  created_at: string;
}

export interface CreateApiTokenRequest {
  name: string;
  expires_in_days?: number;
}

export interface CreatedApiToken {
  id: number;
  name: string;
  token: string;
  expires_at: string;
  created_at: string;
}
