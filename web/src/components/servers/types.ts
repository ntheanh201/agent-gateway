import type { McpServer } from "@/lib/types";

export interface RegistryServer extends McpServer {
  submitter_email?: string | null;
  submitter_username?: string | null;
  submission_note?: string | null;
  proposed_config?: Record<string, unknown> | null;
  review_type?: string;
  user_has_pending_review?: boolean;
}
