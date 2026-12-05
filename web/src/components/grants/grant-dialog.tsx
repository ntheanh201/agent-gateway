import { useEffect, useMemo, useState, type FormEvent } from "react";
import { ErrorAlert } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Checkbox } from "@/components/ui/checkbox";
import { grantsError } from "@/components/grants/grants-api";
import { profileTools, type AgentTool } from "@/components/agents/profile-tools";
import { api } from "@/lib/api";
import type { AgentMaxRisk, GrantableAgent, GrantInput, Profile } from "@/lib/types";

const RISK_ORDER: Record<AgentMaxRisk, number> = { read: 0, write: 1, destructive: 2 };

const RISK_LABELS: Record<AgentMaxRisk, string> = {
  read: "Read only",
  write: "Write (proposals need approval)",
  destructive: "Destructive (proposals need approval)",
};

export function GrantDialog({
  agent,
  open,
  onOpenChange,
  onGranted,
}: {
  agent: GrantableAgent;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called after the grant was created. */
  onGranted: () => void | Promise<void>;
}) {
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [profilesError, setProfilesError] = useState("");
  const [profileId, setProfileId] = useState("");
  const [maxRisk, setMaxRisk] = useState<AgentMaxRisk>(agent.max_risk);
  const [restrict, setRestrict] = useState((agent.allowed_tools?.length ?? 0) > 0);
  const [selected, setSelected] = useState<string[]>([]);
  const [expiresAt, setExpiresAt] = useState("");
  const [toolState, setToolState] = useState<{
    profileId: string;
    tools?: AgentTool[];
    error?: string;
  }>({ profileId: "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // The grant runs on one of the user's own profiles: its servers and
  // credentials are used, never the agent owner's.
  useEffect(() => {
    if (!open || profiles) return;
    let cancelled = false;
    api
      .get<{ profiles?: Profile[] }>("/api/profiles")
      .then((data) => !cancelled && setProfiles(data.profiles ?? []))
      .catch((err) => !cancelled && setProfilesError(grantsError(err)));
    return () => {
      cancelled = true;
    };
  }, [open, profiles]);

  useEffect(() => {
    if (!profileId) return;
    let cancelled = false;
    api
      .get<{ profile: Profile }>(`/api/profiles/${encodeURIComponent(profileId)}`)
      .then((data) => {
        if (!cancelled) setToolState({ profileId, tools: profileTools(data.profile) });
      })
      .catch((err) => {
        if (!cancelled) setToolState({ profileId, error: grantsError(err) });
      });
    return () => {
      cancelled = true;
    };
  }, [profileId]);

  // Reset per-open state so reopening for another agent starts clean.
  useEffect(() => {
    if (!open) return;
    setMaxRisk(agent.max_risk);
    setRestrict((agent.allowed_tools?.length ?? 0) > 0);
    setSelected([]);
    setExpiresAt("");
    setError("");
  }, [open, agent]);

  const loaded = toolState.profileId === profileId;
  const tools = loaded ? toolState.tools : undefined;
  const agentAllowed = useMemo(() => new Set(agent.allowed_tools ?? []), [agent.allowed_tools]);
  // A user tool only helps if the agent may use it too: the effective tool set
  // is the intersection of agent allowed_tools and grant allowed_tools.
  const usableTools = useMemo(
    () => (tools ?? []).filter((tool) => agentAllowed.size === 0 || agentAllowed.has(tool.name)),
    [tools, agentAllowed],
  );

  function toggle(toolName: string, on: boolean) {
    setSelected((previous) =>
      on ? [...previous, toolName] : previous.filter((item) => item !== toolName),
    );
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    setError("");
    if (!profileId) return setError("Choose one of your profiles.");
    if (restrict && selected.length === 0) {
      return setError("Select at least one tool, or allow all tools the agent may use.");
    }
    if (expiresAt && Number.isNaN(new Date(expiresAt).getTime())) {
      return setError("The end date is not a valid date.");
    }
    setBusy(true);
    try {
      const input: GrantInput = {
        agent_id: agent.id,
        profile_id: profileId,
        max_risk: maxRisk,
        allowed_tools: restrict ? selected : [],
        expires_at: expiresAt ? new Date(expiresAt).toISOString() : null,
      };
      await api.post("/api/grants", input);
      await onGranted();
      onOpenChange(false);
    } catch (err) {
      setError(grantsError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>Connect {agent.name}</DialogTitle>
          <DialogDescription>
            {agent.purpose ||
              agent.description ||
              "This agent will act for you within these limits."}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={(event) => void submit(event)} noValidate className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="grant-profile">Your profile</Label>
            <Select
              id="grant-profile"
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
            <p className="text-muted-foreground text-xs">
              The agent runs on this profile of yours, with its servers and credentials.
            </p>
            {profilesError ? <ErrorAlert message={profilesError} /> : null}
            {profiles && profiles.length === 0 ? (
              <p className="text-muted-foreground text-sm">You have no profile yet.</p>
            ) : null}
          </div>

          <div className="space-y-2">
            <Label htmlFor="grant-risk">Risk ceiling</Label>
            <Select
              id="grant-risk"
              value={maxRisk}
              onChange={(e) => setMaxRisk(e.target.value as AgentMaxRisk)}
            >
              {(Object.keys(RISK_ORDER) as AgentMaxRisk[])
                .filter((risk) => RISK_ORDER[risk] <= RISK_ORDER[agent.max_risk])
                .map((risk) => (
                  <option key={risk} value={risk}>
                    {RISK_LABELS[risk]}
                  </option>
                ))}
            </Select>
            <p className="text-muted-foreground text-xs">
              At most what the agent's owner allows ({agent.max_risk}). Writes always need your
              approval.
            </p>
          </div>

          <fieldset className="space-y-2">
            <legend className="text-sm font-medium">Tools</legend>
            <label className="flex items-center gap-3 text-sm">
              <input
                type="radio"
                name="grant_tool_mode"
                checked={!restrict}
                onChange={() => setRestrict(false)}
              />
              All tools the agent may use
            </label>
            <label className="flex items-center gap-3 text-sm">
              <input
                type="radio"
                name="grant_tool_mode"
                checked={restrict}
                onChange={() => setRestrict(true)}
              />
              Only selected tools
            </label>
            {restrict ? (
              <div className="thin-scrollbar max-h-64 space-y-2 overflow-auto rounded-md border p-3">
                {!profileId ? (
                  <p className="text-muted-foreground text-sm">Choose a profile first.</p>
                ) : !loaded ? (
                  <p className="text-muted-foreground text-sm">Loading tools…</p>
                ) : toolState.error ? (
                  <p className="text-destructive text-sm">
                    Could not load the profile's tools: {toolState.error}
                  </p>
                ) : usableTools.length === 0 ? (
                  <p className="text-muted-foreground text-sm">
                    This profile has no tools this agent may use.
                  </p>
                ) : null}
                {usableTools.map((tool) => (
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

          <div className="space-y-2">
            <Label htmlFor="grant-expires">End date (optional)</Label>
            <Input
              id="grant-expires"
              type="date"
              value={expiresAt}
              onChange={(e) => setExpiresAt(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              After this date the agent can no longer act for you.
            </p>
          </div>

          {error ? <ErrorAlert message={error} /> : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={busy}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={busy}>
              {busy ? "Connecting…" : "Grant access"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
