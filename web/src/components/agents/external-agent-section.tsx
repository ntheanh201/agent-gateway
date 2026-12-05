import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { ErrorAlert } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { agentError } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import type { Agent, AgentCard, DeclaredLlm, DeclaredMcp } from "@/lib/types";

/** One declared LLM/MCP row editor. Kept narrow on purpose: the two row
 * shapes differ in one field (model vs url) and the editors stay in lockstep. */
function DeclaredRows({
  kind,
  rows,
  onChange,
}: {
  kind: "llm" | "mcp";
  rows: DeclaredLlm[] | DeclaredMcp[];
  onChange: (rows: DeclaredLlm[] | DeclaredMcp[]) => void;
}) {
  const isLlm = kind === "llm";
  const viaOptions = isLlm
    ? [
        { value: "aigw", label: "via AIGW (governed)" },
        { value: "direct", label: "direct (declared, not governed)" },
      ]
    : [
        { value: "gateway", label: "via gateway profile (governed)" },
        { value: "direct", label: "direct (declared, not governed)" },
      ];
  const llmRows = isLlm ? (rows as DeclaredLlm[]) : [];
  const mcpRows = isLlm ? [] : (rows as DeclaredMcp[]);
  return (
    <div className="space-y-2">
      {llmRows.map((row, i) => (
        <div key={i} className="flex flex-wrap items-center gap-2">
          <Input
            aria-label={`LLM ${i + 1} name`}
            placeholder="LiteLLM"
            value={row.name}
            onChange={(e) =>
              onChange(llmRows.map((r, j) => (j === i ? { ...r, name: e.target.value } : r)))
            }
            className="w-36"
          />
          <Input
            aria-label={`LLM ${i + 1} model`}
            placeholder="gpt-4o-mini"
            value={row.model}
            onChange={(e) =>
              onChange(llmRows.map((r, j) => (j === i ? { ...r, model: e.target.value } : r)))
            }
            className="w-56"
          />
          <Select
            aria-label={`Route ${i + 1}`}
            value={row.via}
            onChange={(e) =>
              onChange(
                llmRows.map((r, j) =>
                  j === i ? { ...r, via: e.target.value as DeclaredLlm["via"] } : r,
                ),
              )
            }
            className="w-60"
          >
            {viaOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </Select>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={`Remove LLM ${i + 1}`}
            onClick={() => onChange(llmRows.filter((_, j) => j !== i))}
          >
            ✕
          </Button>
        </div>
      ))}
      {mcpRows.map((row, i) => (
        <div key={i} className="flex flex-wrap items-center gap-2">
          <Input
            aria-label={`MCP server ${i + 1} name`}
            placeholder="ops-mcp"
            value={row.name}
            onChange={(e) =>
              onChange(mcpRows.map((r, j) => (j === i ? { ...r, name: e.target.value } : r)))
            }
            className="w-36"
          />
          <Input
            aria-label={`MCP server ${i + 1} URL`}
            placeholder="https://ops-mcp:8822/mcp"
            value={row.url}
            onChange={(e) =>
              onChange(mcpRows.map((r, j) => (j === i ? { ...r, url: e.target.value } : r)))
            }
            className="w-56"
          />
          <Select
            aria-label={`Route ${i + 1}`}
            value={row.via}
            onChange={(e) =>
              onChange(
                mcpRows.map((r, j) =>
                  j === i ? { ...r, via: e.target.value as DeclaredMcp["via"] } : r,
                ),
              )
            }
            className="w-60"
          >
            {viaOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </Select>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={`Remove MCP server ${i + 1}`}
            onClick={() => onChange(mcpRows.filter((_, j) => j !== i))}
          >
            ✕
          </Button>
        </div>
      ))}
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={() =>
          onChange(
            isLlm
              ? [...(rows as DeclaredLlm[]), { name: "", model: "", endpoint: "", via: "aigw" }]
              : [...(rows as DeclaredMcp[]), { name: "", url: "", via: "gateway" }],
          )
        }
      >
        + Add {isLlm ? "LLM" : "MCP server"}
      </Button>
    </div>
  );
}

/** Preview of the fetched agent card: name, skills, interfaces, capabilities. */
export function CardPreview({ card, error }: { card: AgentCard | null; error: string }) {
  if (error) return <ErrorAlert message={error} />;
  if (!card) return null;
  const interfaces = card.supportedInterfaces ?? [];
  const preferred = interfaces[0];
  return (
    <div className="bg-muted space-y-2 rounded-md p-3 text-sm" data-testid="card-preview">
      <div className="flex items-center gap-2">
        <span className="font-semibold">{card.name ?? "Unnamed agent"}</span>
        {card.version ? <Badge variant="outline">v{card.version}</Badge> : null}
        {card.capabilities?.streaming ? <Badge variant="secondary">streaming</Badge> : null}
      </div>
      {card.description ? (
        <p className="text-muted-foreground line-clamp-2 text-xs">{card.description}</p>
      ) : null}
      {interfaces.length > 0 ? (
        <div className="text-xs">
          <span className="font-medium">Interfaces: </span>
          {interfaces
            .map((i) => `${i.protocolBinding}${i === preferred ? " (preferred)" : ""}`)
            .join(", ")}
        </div>
      ) : null}
      {card.skills?.length ? (
        <div className="text-xs">
          <span className="font-medium">Skills: </span>
          <ul className="mt-1 space-y-0.5">
            {card.skills.slice(0, 6).map((skill) => (
              <li key={skill.id}>
                <span className="font-medium">{skill.name}</span>
                {skill.description ? ` — ${skill.description}` : ""}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {card.defaultInputModes?.length || card.defaultOutputModes?.length ? (
        <div className="text-muted-foreground text-xs">
          {card.defaultInputModes?.join(", ")} → {card.defaultOutputModes?.join(", ")}
        </div>
      ) : null}
    </div>
  );
}

/** "Where does this agent run?" — hosted here or external (declared). */
export function ExternalAgentSection({
  agent,
  values,
  onChange,
}: {
  agent?: Agent;
  values: ExternalValues;
  onChange: (values: ExternalValues) => void;
}) {
  const [cardPreview, setCardPreview] = useState<AgentCard | null>(null);
  const [cardError, setCardError] = useState("");
  const [fetching, setFetching] = useState(false);
  const set = <K extends keyof ExternalValues>(key: K, value: ExternalValues[K]) =>
    onChange({ ...values, [key]: value });

  async function fetchCard() {
    setFetching(true);
    setCardError("");
    setCardPreview(null);
    try {
      // The preview comes from the same fetch the gateway stores; agent JSON
      // returns the last fetched card, so refresh first and read it back.
      const data = await api.post<Agent>(`/api/agents/${agent?.id}/card/refresh`);
      setCardPreview(data.agent_card ?? null);
      if (data.card_error) setCardError(data.card_error);
    } catch (err) {
      setCardError(agentError(err));
    } finally {
      setFetching(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Where does this agent run?</CardTitle>
        <CardDescription>
          Hosted agents run on this platform's profile and key. External agents are declarations of
          agents their team runs elsewhere; the gateway fronts their A2A endpoint.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <fieldset className="space-y-3" disabled={Boolean(agent)}>
          <legend className="mb-1 text-sm font-medium">Kind</legend>
          <label className="flex items-start gap-3 text-sm">
            <input
              type="radio"
              name="agent-kind"
              aria-label="Hosted here"
              checked={values.kind === "hosted"}
              onChange={() => set("kind", "hosted")}
            />
            <span>
              <span className="block font-medium">Hosted here</span>
              <span className="text-muted-foreground block text-xs">
                Runs against a profile of this platform, with an agt_ key.
              </span>
            </span>
          </label>
          <label className="flex items-start gap-3 text-sm">
            <input
              type="radio"
              name="agent-kind"
              aria-label="External"
              checked={values.kind === "external"}
              onChange={() => set("kind", "external")}
            />
            <span>
              <span className="block font-medium">External</span>
              <span className="text-muted-foreground block text-xs">
                The team keeps its framework, hosting and prompts; the gateway declares, fronts and
                audits its A2A endpoint.
              </span>
            </span>
          </label>
        </fieldset>

        {values.kind === "external" ? (
          <div className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="agent-team">Team</Label>
                <Input
                  id="agent-team"
                  placeholder="Ticketing"
                  value={values.team}
                  onChange={(e) => set("team", e.target.value)}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="agent-framework">Framework</Label>
                <Input
                  id="agent-framework"
                  placeholder="a2a-sdk (Python), LangGraph, …"
                  value={values.framework}
                  onChange={(e) => set("framework", e.target.value)}
                />
              </div>
            </div>
            <div className="space-y-2">
              <Label htmlFor="agent-endpoint">A2A endpoint URL</Label>
              <Input
                id="agent-endpoint"
                placeholder="http://planner-agent:8831"
                value={values.endpointUrl}
                onChange={(e) => set("endpointUrl", e.target.value)}
              />
              <p className="text-muted-foreground text-xs">
                The base URL the gateway forwards A2A calls to; the card is read from{" "}
                <code>&lt;endpoint&gt;/.well-known/agent-card.json</code> unless a card URL is set.
              </p>
            </div>
            <div className="space-y-2">
              <Label htmlFor="agent-card-url">Card URL (optional)</Label>
              <Input
                id="agent-card-url"
                placeholder="https://team.example/agents/planner/card.json"
                value={values.cardUrl}
                onChange={(e) => set("cardUrl", e.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="agent-prompt-summary">Prompt summary</Label>
              <Textarea
                id="agent-prompt-summary"
                placeholder="What the agent's system prompt tells it to do — written by you, never the prompt itself."
                value={values.promptSummary}
                onChange={(e) => set("promptSummary", e.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label>Declared LLMs</Label>
              <DeclaredRows
                kind="llm"
                rows={values.declaredLlm}
                onChange={(rows) => set("declaredLlm", rows as DeclaredLlm[])}
              />
            </div>
            <div className="space-y-2">
              <Label>Declared MCP servers</Label>
              <DeclaredRows
                kind="mcp"
                rows={values.declaredMcp}
                onChange={(rows) => set("declaredMcp", rows as DeclaredMcp[])}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="agent-upstream-token">Upstream bearer token (write-only)</Label>
              <Input
                id="agent-upstream-token"
                type="password"
                placeholder={
                  agent?.upstream_auth?.type === "bearer" ? "A token is stored" : "None stored"
                }
                value={values.upstreamToken}
                onChange={(e) => set("upstreamToken", e.target.value)}
              />
              <p className="text-muted-foreground text-xs">
                Sent as <code>Authorization: Bearer …</code> when the gateway forwards to the agent.
                Never shown again after saving.
              </p>
            </div>
            {agent ? (
              <div className="space-y-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={fetching}
                  onClick={() => void fetchCard()}
                >
                  {fetching ? "Fetching…" : "Fetch card"}
                </Button>
                <CardPreview card={cardPreview} error={cardError} />
              </div>
            ) : null}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}

/** Form state of the external section, kept by the parent form. */
export interface ExternalValues {
  kind: "hosted" | "external";
  team: string;
  framework: string;
  endpointUrl: string;
  cardUrl: string;
  promptSummary: string;
  declaredLlm: DeclaredLlm[];
  declaredMcp: DeclaredMcp[];
  upstreamToken: string;
}

export function emptyExternalValues(): ExternalValues {
  return {
    kind: "hosted",
    team: "",
    framework: "",
    endpointUrl: "",
    cardUrl: "",
    promptSummary: "",
    declaredLlm: [],
    declaredMcp: [],
    upstreamToken: "",
  };
}

export function externalValuesFromAgent(agent: Agent): ExternalValues {
  return {
    kind: agent.kind ?? "hosted",
    team: agent.team ?? "",
    framework: agent.framework ?? "",
    endpointUrl: agent.endpoint_url ?? "",
    cardUrl: agent.card_url ?? "",
    promptSummary: agent.prompt_summary ?? "",
    declaredLlm: agent.declared?.llm ?? [],
    declaredMcp: agent.declared?.mcp ?? [],
    upstreamToken: "",
  };
}
