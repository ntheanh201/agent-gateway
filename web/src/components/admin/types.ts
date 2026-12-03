import type { Capability, Role, User } from "@/lib/types";

export interface UserSummary extends User {
  profile_count: number;
  total_server_installations: number;
  role_count: number;
}

export interface UserProfileServer {
  id: string;
  name: string;
  server_name: string;
  status: string;
  created_at: string;
}

export interface UserProfile {
  id: string;
  name: string;
  description?: string | null;
  is_public: boolean;
  created_at: string;
  modified_at?: string;
  server_count: number;
  enabled_server_count: number;
  servers: UserProfileServer[];
}

export interface UserDetail extends User {
  profiles: UserProfile[];
}

export interface UserRolesResponse {
  user_id: string;
  roles: Role[];
  capabilities: Capability[];
}

export interface AuditLogEntry {
  id: string;
  event: string;
  user_id: string;
  user_email: string;
  timestamp: string;
  details: Record<string, unknown>;
  created_at?: string | null;
}

export interface AuditLogsResponse {
  logs: AuditLogEntry[];
  pagination: { limit: number; offset: number; total: number };
}

export interface AuditStatsSummary {
  total_events: number;
  recent_events: number;
  top_users: Array<{ email: string; username: string; activity_count: string | number }>;
}

export interface AuditStatsResponse {
  event_stats: Array<{ event: string; count: string | number }>;
  summary: AuditStatsSummary;
}

export interface AuditEventOption {
  event: string;
  count: number;
  description?: string;
}

export interface AuditEventsResponse {
  events: AuditEventOption[];
}
