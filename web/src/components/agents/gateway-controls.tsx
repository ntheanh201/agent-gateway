import { useCallback, useEffect, useState } from "react";
import { OctagonAlert, Power } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { ErrorAlert } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { agentError } from "@/components/agents/agent-api";
import { AigwConnectionChip } from "@/components/agents/aigw-connection-chip";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { GatewaySettings } from "@/lib/types";

const PATH = "/api/gateway/settings";

/** Platform-wide switches; render only for users who can manage the registry. */
export function GatewayControls() {
  const [settings, setSettings] = useState<GatewaySettings | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [confirmOpen, setConfirmOpen] = useState(false);

  const load = useCallback(async () => {
    setError("");
    try {
      setSettings(await api.get<GatewaySettings>(PATH));
    } catch (err) {
      setError(agentError(err));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function save(patch: Partial<GatewaySettings>) {
    if (!settings) return;
    setBusy(true);
    setError("");
    try {
      // Re-read first so a switch another admin just flipped is not overwritten.
      const current = await api.get<GatewaySettings>(PATH);
      const next = {
        kill_switch: current.kill_switch,
        require_registered_agents: current.require_registered_agents,
        ...patch,
      };
      await api.put(PATH, next);
      setSettings(next);
    } catch (err) {
      setError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  const killed = settings?.kill_switch ?? false;

  return (
    <Card className={cn(killed && "border-red-500")}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <OctagonAlert className={cn("size-4", killed && "text-red-600")} />
          Gateway controls
        </CardTitle>
        <CardDescription>These switches apply to the whole platform.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-1">
            <p className="text-sm font-medium">
              Kill switch:{" "}
              <span className={killed ? "text-red-600" : undefined}>
                {settings ? (killed ? "ON, every tool call is blocked" : "off") : "…"}
              </span>
            </p>
            <p className="text-muted-foreground text-sm">
              Blocks every tool call through the gateway, from agents and personal keys alike.
            </p>
          </div>
          <Button
            variant={killed ? "outline" : "destructive"}
            disabled={!settings || busy}
            onClick={() => (killed ? void save({ kill_switch: false }) : setConfirmOpen(true))}
          >
            <Power />
            {killed ? "Turn kill switch off" : "Turn kill switch on"}
          </Button>
        </div>
        <div className="flex items-start gap-3 border-t pt-4">
          <Checkbox
            id="require-registered"
            checked={settings?.require_registered_agents ?? false}
            disabled={!settings || busy}
            onCheckedChange={(checked) =>
              void save({ require_registered_agents: checked === true })
            }
          />
          <div className="space-y-1">
            <Label htmlFor="require-registered">Require registered agents</Label>
            <p className="text-muted-foreground text-sm">
              Refuse MCP connections that are not a registered agent, such as personal API keys and
              unbound OAuth clients.
            </p>
          </div>
        </div>
        <div className="flex items-start gap-3 border-t pt-4">
          <div className="space-y-1">
            <p className="text-sm font-medium">AI Gateway (LLM access)</p>
            <p className="text-muted-foreground text-sm">
              Where agent LLM keys live. Set AIGW_BASE_URL to connect it.
            </p>
            <AigwConnectionChip />
          </div>
        </div>
      </CardContent>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="Turn the kill switch on?"
        description="Every agent is blocked immediately, along with every other tool call through the gateway, until an administrator turns the switch off."
        confirmLabel="Block all agents"
        destructive
        onConfirm={() => save({ kill_switch: true })}
      />
    </Card>
  );
}
