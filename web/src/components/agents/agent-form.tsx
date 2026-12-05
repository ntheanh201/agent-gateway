import { useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { ErrorAlert } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { agentError } from "@/components/agents/agent-api";
import { profileTools, type AgentTool } from "@/components/agents/profile-tools";
import {
  ExternalAgentSection,
  emptyExternalValues,
  externalValuesFromAgent,
  type ExternalValues,
} from "@/components/agents/external-agent-section";
import {
  LlmSettingsFields,
  parseLlmSettings,
  settingsFromAgent,
  type LlmSettings,
} from "@/components/agents/llm-settings-fields";
import { useAigwConnections } from "@/components/agents/use-aigw-connections";
import { api } from "@/lib/api";
import type { Agent, AgentAudience, AgentInput, AgentMaxRisk, Profile } from "@/lib/types";

const RISK_LEVELS: { value: AgentMaxRisk; label: string; help: string }[] = [
  {
    value: "read",
    label: "Read",
    help: "Can only look things up. Tools that change or delete anything are hidden from it.",
  },
  {
    value: "write",
    label: "Write",
    help: "Can also ask to create or change data. Each such call waits for a human to approve it.",
  },
  {
    value: "destructive",
    label: "Destructive",
    help: "Can also ask to delete or disrupt things, such as restarts. Each such call waits for a human to approve it.",
  },
];

const RISK_ORDER: Record<AgentMaxRisk, number> = { read: 0, write: 1, destructive: 2 };

const LIMITS = [
  { key: "rate_per_minute", label: "Calls per minute", min: 1 },
  { key: "calls_per_day", label: "Calls per day", min: 1 },
  { key: "proposals_per_day", label: "Proposals per day", min: 0 },
] as const;

type LimitKey = (typeof LIMITS)[number]["key"];

export function AgentForm({
  agent,
  needsReapproval = false,
  submitLabel,
  onSubmit,
  onCancel,
}: {
  /** Present when editing; the profile of an existing agent is not changed here. */
  agent?: Agent;
  /** The editor cannot approve, so widening the risk sends the agent back to pending. */
  needsReapproval?: boolean;
  submitLabel: string;
  onSubmit: (input: AgentInput) => Promise<void>;
  onCancel?: () => void;
}) {
  const [name, setName] = useState(agent?.name ?? "");
  const [purpose, setPurpose] = useState(agent?.purpose ?? "");
  const [description, setDescription] = useState(agent?.description ?? "");
  const [profileId, setProfileId] = useState(agent?.profile?.id ?? "");
  const [maxRisk, setMaxRisk] = useState<AgentMaxRisk>(agent?.max_risk ?? "write");
  const [audience, setAudience] = useState<AgentAudience>(agent?.audience ?? "owner");
  const [discoverable, setDiscoverable] = useState(agent?.discoverable ?? false);
  const [restrict, setRestrict] = useState((agent?.allowed_tools?.length ?? 0) > 0);
  const [selected, setSelected] = useState<string[]>(agent?.allowed_tools ?? []);
  const [external, setExternal] = useState<ExternalValues>(() =>
    agent ? externalValuesFromAgent(agent) : emptyExternalValues(),
  );
  const [limits, setLimits] = useState<Record<LimitKey, string>>(() => ({
    rate_per_minute: String(agent?.rate_per_minute ?? 60),
    calls_per_day: String(agent?.calls_per_day ?? 1000),
    proposals_per_day: String(agent?.proposals_per_day ?? 50),
  }));
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [profilesError, setProfilesError] = useState("");
  const { connections, connectionModels, modelsLoading } = useAigwConnections();
  const [llm, setLlm] = useState<LlmSettings>(() =>
    settingsFromAgent({
      enabled: false,
      connection_id: null,
      models: [],
      budget_usd: null,
      budget_duration: "30d",
      rpm: null,
      tpm: null,
    }),
  );
  const [toolState, setToolState] = useState<{
    profileId: string;
    tools?: AgentTool[];
    error?: string;
  }>({ profileId: "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const editing = Boolean(agent);

  useEffect(() => {
    if (editing) return;
    let cancelled = false;
    api
      .get<{ profiles?: Profile[] }>("/api/profiles")
      .then((data) => !cancelled && setProfiles(data.profiles ?? []))
      .catch((err) => !cancelled && setProfilesError(agentError(err)));
    return () => {
      cancelled = true;
    };
  }, [editing]);

  useEffect(() => {
    if (!profileId) return;
    let cancelled = false;
    api
      .get<{ profile: Profile }>(`/api/profiles/${encodeURIComponent(profileId)}`)
      .then((data) => {
        if (!cancelled) setToolState({ profileId, tools: profileTools(data.profile) });
      })
      .catch((err) => {
        if (!cancelled) setToolState({ profileId, error: agentError(err) });
      });
    return () => {
      cancelled = true;
    };
  }, [profileId]);

  const loaded = toolState.profileId === profileId;
  const tools = loaded ? toolState.tools : undefined;
  // Keep already-selected names visible even if the profile no longer offers them.
  const unavailable = tools
    ? selected.filter((toolName) => !tools.some((tool) => tool.name === toolName))
    : [];
  const raisesRisk = agent && needsReapproval && RISK_ORDER[maxRisk] > RISK_ORDER[agent.max_risk];

  function toggle(toolName: string, on: boolean) {
    setSelected((previous) =>
      on ? [...previous, toolName] : previous.filter((item) => item !== toolName),
    );
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    setError("");
    if (!name.trim()) return setError("Give the agent a name.");
    const externalKind = external.kind === "external";
    if (!externalKind && !profileId) return setError("Choose a profile.");
    // An empty list means "every tool" to the server, so never send it by accident.
    if (!externalKind && restrict && selected.length === 0) {
      return setError("Select at least one tool, or allow all tools of the profile.");
    }
    const numbers = {} as Record<LimitKey, number>;
    for (const limit of LIMITS) {
      const value = Number(limits[limit.key]);
      if (!limits[limit.key].trim() || !Number.isInteger(value) || value < limit.min) {
        return setError(`${limit.label} must be a whole number of at least ${limit.min}.`);
      }
      numbers[limit.key] = value;
    }
    if (externalKind && !external.endpointUrl.trim()) {
      return setError("Give the external agent's A2A endpoint URL.");
    }
    setBusy(true);
    try {
      const llmBody = parseLlmSettings(llm, setError);
      if (!llmBody) {
        setBusy(false);
        return;
      }
      const base: AgentInput = {
        name: name.trim(),
        purpose: purpose.trim(),
        description: description.trim(),
        max_risk: maxRisk,
        audience,
        discoverable,
        allowed_tools: !externalKind && restrict ? selected : [],
        ...numbers,
        llm: llmBody,
      };
      await onSubmit(
        externalKind
          ? {
              ...base,
              kind: "external",
              team: external.team.trim(),
              framework: external.framework.trim(),
              endpoint_url: external.endpointUrl.trim(),
              card_url: external.cardUrl.trim(),
              prompt_summary: external.promptSummary.trim(),
              declared: {
                llm: external.declaredLlm,
                mcp: external.declaredMcp,
              },
              // Only send a token when one was typed: the field is write-only
              // and the server clears stored tokens when a new endpoint host appears.
              ...(external.upstreamToken.trim()
                ? {
                    upstream_auth: {
                      type: "bearer" as const,
                      token: external.upstreamToken.trim(),
                    },
                  }
                : {}),
            }
          : { ...base, profile_id: profileId, kind: "hosted" },
      );
    } catch (err) {
      setError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={(event) => void submit(event)} noValidate className="space-y-6">
      <ExternalAgentSection agent={agent} values={external} onChange={setExternal} />

      {external.kind === "hosted" ? (
        <>
          <Card>
            <CardHeader>
              <CardTitle>Identity</CardTitle>
              <CardDescription>What this agent is and why it exists.</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="agent-name">Name</Label>
                <Input id="agent-name" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
              <div className="space-y-2">
                <Label htmlFor="agent-purpose">Purpose</Label>
                <Input
                  id="agent-purpose"
                  placeholder="Triage service incidents during the night shift"
                  value={purpose}
                  onChange={(e) => setPurpose(e.target.value)}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="agent-description">Description</Label>
                <Textarea
                  id="agent-description"
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="agent-profile">Profile</Label>
                {agent ? (
                  <Input id="agent-profile" value={agent.profile?.name ?? "No profile"} disabled />
                ) : (
                  <Select
                    id="agent-profile"
                    value={profileId}
                    onChange={(e) => {
                      setProfileId(e.target.value);
                      setSelected([]);
                    }}
                  >
                    <option value="">{profiles ? "Choose a profile" : "Loading profiles…"}</option>
                    {(profiles ?? []).map((profile) => (
                      <option key={profile.id} value={profile.id}>
                        {profile.name}
                      </option>
                    ))}
                  </Select>
                )}
                {profilesError ? <ErrorAlert message={profilesError} /> : null}
                {profiles && profiles.length === 0 ? (
                  <p className="text-muted-foreground text-sm">
                    You have no profile yet.{" "}
                    <Link to="/profiles/create" className="underline underline-offset-4">
                      Create one first
                    </Link>
                    .
                  </p>
                ) : null}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Permissions</CardTitle>
              <CardDescription>
                The most this agent can ever do through the gateway.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-6">
              <fieldset className="space-y-3">
                <legend className="mb-2 text-sm font-medium">Maximum risk</legend>
                {RISK_LEVELS.map((level) => (
                  <label key={level.value} className="flex cursor-pointer items-start gap-3">
                    <input
                      type="radio"
                      name="max_risk"
                      className="mt-1"
                      aria-label={level.label}
                      checked={maxRisk === level.value}
                      onChange={() => setMaxRisk(level.value)}
                    />
                    <span>
                      <span className="block text-sm font-medium">{level.label}</span>
                      <span className="text-muted-foreground block text-sm">{level.help}</span>
                    </span>
                  </label>
                ))}
                {raisesRisk ? (
                  <p className="text-sm text-amber-700 dark:text-amber-300">
                    Raising the maximum risk sets the agent back to pending until an administrator
                    approves it again.
                  </p>
                ) : null}
              </fieldset>

              <fieldset className="space-y-3">
                <legend className="mb-2 text-sm font-medium">Allowed tools</legend>
                <label className="flex items-center gap-3 text-sm">
                  <input
                    type="radio"
                    name="tool_mode"
                    checked={!restrict}
                    onChange={() => setRestrict(false)}
                  />
                  All tools of the profile, including ones added later
                </label>
                <label className="flex items-center gap-3 text-sm">
                  <input
                    type="radio"
                    name="tool_mode"
                    checked={restrict}
                    onChange={() => setRestrict(true)}
                  />
                  Only selected tools
                </label>
                {restrict ? (
                  <div className="thin-scrollbar max-h-72 space-y-2 overflow-auto rounded-md border p-3">
                    {!profileId ? (
                      <p className="text-muted-foreground text-sm">Choose a profile first.</p>
                    ) : !loaded ? (
                      <p className="text-muted-foreground text-sm">Loading tools…</p>
                    ) : toolState.error ? (
                      <p className="text-destructive text-sm">
                        Could not load the profile's tools: {toolState.error}
                      </p>
                    ) : tools?.length === 0 ? (
                      <p className="text-muted-foreground text-sm">
                        This profile has no enabled tools on an active server.
                      </p>
                    ) : null}
                    {[
                      ...(tools ?? []),
                      ...(tools ? unavailable : selected).map((toolName): AgentTool => ({
                        name: toolName,
                        installation: "",
                        description: tools ? "Not currently offered by the profile" : undefined,
                      })),
                    ].map((tool) => (
                      <label key={tool.name} className="flex cursor-pointer items-start gap-3">
                        <Checkbox
                          aria-label={tool.name}
                          className="mt-0.5"
                          checked={selected.includes(tool.name)}
                          onCheckedChange={(checked) => toggle(tool.name, checked === true)}
                        />
                        <span className="min-w-0">
                          <code className="block text-xs break-all">{tool.name}</code>
                          {tool.description ? (
                            <span className="text-muted-foreground line-clamp-2 block text-xs">
                              {tool.description}
                            </span>
                          ) : null}
                        </span>
                      </label>
                    ))}
                  </div>
                ) : null}
              </fieldset>
            </CardContent>
          </Card>
        </>
      ) : null}

      <Card>
        <CardHeader>
          <CardTitle>Audience</CardTitle>
          <CardDescription>Who this agent may act for.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="agent-audience">Audience</Label>
            <Select
              id="agent-audience"
              value={audience}
              onChange={(e) => {
                setAudience(e.target.value as AgentAudience);
                if (e.target.value !== "users") setDiscoverable(false);
              }}
            >
              <option value="owner">Only me</option>
              <option value="users">Users who grant it</option>
            </Select>
            <p className="text-muted-foreground text-xs">
              {audience === "users"
                ? "Any user can connect the agent from the Connected agents page; each user grants their own profile, risk ceiling and tools."
                : "The agent acts only for you, on your profile. Other users cannot connect it."}
            </p>
          </div>
          <label className="flex items-start gap-3 text-sm">
            <input
              type="checkbox"
              aria-label="Discoverable in the catalog"
              className="mt-1"
              disabled={audience !== "users"}
              checked={audience === "users" && discoverable}
              onChange={(e) => setDiscoverable(e.target.checked)}
            />
            <span>
              <span className="block font-medium">Discoverable in the catalog</span>
              <span className="text-muted-foreground block text-xs">
                Lists the agent in the public discovery catalog (Discover page), so users can find
                it. Needs the users audience.
              </span>
            </span>
          </label>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>LLM access</CardTitle>
          <CardDescription>
            Give this agent its own key for the company AI Gateway, with a model allow-list, budget
            and rate limits.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <label className="flex items-center gap-3 text-sm">
            <input
              type="checkbox"
              aria-label="Enable LLM access"
              checked={llm.enabled}
              onChange={(e) => setLlm({ ...llm, enabled: e.target.checked })}
            />
            Enable LLM access through the AI Gateway (AIGW)
          </label>
          {llm.enabled ? (
            <LlmSettingsFields
              settings={llm}
              onChange={setLlm}
              connections={connections ?? []}
              connectionModels={connectionModels}
              modelsLoading={modelsLoading}
            />
          ) : null}
          {needsReapproval ? (
            <p className="text-muted-foreground text-xs">
              Widening budget, rate limits or models later sends the agent back for approval.
            </p>
          ) : null}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Limits</CardTitle>
          <CardDescription>
            Calls beyond a limit are refused until the window resets.
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-3">
          {LIMITS.map((limit) => (
            <div key={limit.key} className="space-y-2">
              <Label htmlFor={limit.key}>{limit.label}</Label>
              <Input
                id={limit.key}
                type="number"
                min={limit.min}
                value={limits[limit.key]}
                onChange={(e) =>
                  setLimits((previous) => ({ ...previous, [limit.key]: e.target.value }))
                }
              />
            </div>
          ))}
        </CardContent>
      </Card>

      {error ? <ErrorAlert message={error} /> : null}

      <div className="flex gap-2">
        <Button type="submit" disabled={busy}>
          {busy ? "Saving…" : submitLabel}
        </Button>
        {onCancel ? (
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy}>
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}
