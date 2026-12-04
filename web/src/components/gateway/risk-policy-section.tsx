import { useCallback, useEffect, useState } from "react";
import { ShieldAlert } from "lucide-react";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { api } from "@/lib/api";
import { parseError } from "@/lib/utils";
import type { RiskClass, ToolPolicy } from "@/lib/types";

const RISKS: RiskClass[] = ["read", "write", "destructive", "blocked"];
const TEMPLATE_PLACEHOLDER = "Restart service {{arg.service_id}} at site {{arg.site}}";

interface Draft {
  risk: RiskClass;
  effect_template: string;
}

/** Per-tool risk classes of a registry server. Mount only for `manage-registry`. */
export function RiskPolicySection({
  serverId,
  refreshKey = "",
}: {
  serverId: string;
  /** Change it to reload the rows, e.g. after the tool list was refreshed. */
  refreshKey?: string;
}) {
  const [policies, setPolicies] = useState<ToolPolicy[] | null>(null);
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [saving, setSaving] = useState<Record<string, boolean>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [loadError, setLoadError] = useState("");

  const load = useCallback(async () => {
    setLoadError("");
    try {
      const data = await api.get<{ policies?: ToolPolicy[] }>("/api/gateway/policies", {
        server_id: serverId,
      });
      setPolicies(data.policies ?? []);
    } catch (error) {
      setLoadError(parseError(error));
    }
  }, [serverId]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  async function save(policy: ToolPolicy, draft: Draft) {
    const name = policy.tool_name;
    setSaving((s) => ({ ...s, [name]: true }));
    setErrors((e) => ({ ...e, [name]: "" }));
    try {
      await api.put(
        `/api/gateway/policies/${encodeURIComponent(serverId)}/${encodeURIComponent(name)}`,
        draft,
      );
      setPolicies((rows) =>
        (rows ?? []).map((row) =>
          row.tool_name === name ? { ...row, ...draft, source: "policy" } : row,
        ),
      );
      setDrafts(({ [name]: _saved, ...rest }) => rest);
    } catch (error) {
      setErrors((e) => ({ ...e, [name]: parseError(error) }));
    } finally {
      setSaving((s) => ({ ...s, [name]: false }));
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ShieldAlert className="size-5" />
          Risk policy
        </CardTitle>
        <CardDescription>
          Read tools run directly. Write and destructive tools wait for human approval. Blocked
          tools never run. The effect template is the sentence the approver reads.
        </CardDescription>
      </CardHeader>
      <CardContent>
        {loadError ? <ErrorAlert message={loadError} onRetry={() => void load()} /> : null}
        {!policies ? (
          loadError ? null : (
            <LoadingState label="Loading risk policy..." />
          )
        ) : policies.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            No tools known for this server yet. Refresh the tool list first.
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Tool</TableHead>
                <TableHead>Risk</TableHead>
                <TableHead className="w-full">Effect template</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {policies.map((policy) => {
                const name = policy.tool_name;
                const saved: Draft = {
                  risk: policy.risk,
                  effect_template: policy.effect_template ?? "",
                };
                const draft = drafts[name] ?? saved;
                const dirty =
                  draft.risk !== saved.risk || draft.effect_template !== saved.effect_template;
                const edit = (patch: Partial<Draft>) =>
                  setDrafts((d) => ({ ...d, [name]: { ...draft, ...patch } }));
                return (
                  <TableRow key={name}>
                    <TableCell className="align-top">
                      <code className="text-sm font-medium">{name}</code>
                      <div className="mt-1">
                        <Badge variant={policy.source === "policy" ? "secondary" : "outline"}>
                          {policy.source}
                        </Badge>
                      </div>
                    </TableCell>
                    <TableCell className="align-top">
                      <Select
                        aria-label={`Risk for ${name}`}
                        className="min-w-32"
                        value={draft.risk}
                        onChange={(event) => edit({ risk: event.target.value as RiskClass })}
                      >
                        {RISKS.map((risk) => (
                          <option key={risk} value={risk}>
                            {risk}
                          </option>
                        ))}
                      </Select>
                    </TableCell>
                    <TableCell className="align-top">
                      <Input
                        aria-label={`Effect template for ${name}`}
                        className="min-w-56"
                        placeholder={TEMPLATE_PLACEHOLDER}
                        value={draft.effect_template}
                        onChange={(event) => edit({ effect_template: event.target.value })}
                      />
                      {errors[name] ? (
                        <p role="alert" className="text-destructive mt-1 text-xs whitespace-normal">
                          {errors[name]}
                        </p>
                      ) : null}
                    </TableCell>
                    <TableCell className="align-top">
                      <Button
                        size="sm"
                        aria-label={`Save policy for ${name}`}
                        // A non-policy row can be saved unchanged to pin its current class.
                        disabled={saving[name] || (!dirty && policy.source === "policy")}
                        onClick={() => void save(policy, draft)}
                      >
                        {saving[name] ? "Saving…" : "Save"}
                      </Button>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  );
}
