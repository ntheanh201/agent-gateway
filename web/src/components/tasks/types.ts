import type { Run, Task } from "@/lib/types";

/** The list endpoint enriches tasks with joined names and run metadata. */
export interface TaskRunSummary {
  id: string;
  name: string;
  slug?: string | null;
  status: string;
  started_at?: string | null;
  completed_at?: string | null;
  tool_calls_count?: number;
}

export interface TaskWithMeta extends Task {
  default_profile_name?: string | null;
  default_model_provider_name?: string | null;
  default_provider_type?: string | null;
  total_runs?: number;
  latest_run?: TaskRunSummary | null;
  run_count?: number;
}

export interface RunWithMeta extends Run {
  task_name?: string;
  task_slug?: string;
  profile_name?: string | null;
  model_provider_name?: string | null;
  provider_type?: string | null;
}

export interface TaskFormSettings {
  max_tokens: number;
  temperature?: number;
}

export const DEFAULT_STRUCTURED_SCHEMA = `{
  "type": "object",
  "properties": {
    "result": { "type": "string", "description": "The result of the task" }
  },
  "required": ["result"]
}`;

export const DEFAULT_MAX_TOKENS = 4000;
