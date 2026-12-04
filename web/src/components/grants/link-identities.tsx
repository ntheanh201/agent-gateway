import { useEffect, useState } from "react";
import { Copy, Link2, RefreshCw, Trash2 } from "lucide-react";
import { ConfirmButton } from "@/components/common/confirm-dialog";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { CopyBox } from "@/components/agents/keys-section";
import { createLinkCode, fetchMyLinks, grantsError, unlink } from "@/components/grants/grants-api";
import { copyToClipboard, formatDateTime } from "@/lib/utils";
import type { UserLink } from "@/lib/types";

/**
 * Countdown shown next to a fresh link code ("send this code to the agent in
 * chat"); ticks every second until the code expires.
 */
function useCountdown(expiresAt: string | null): string {
  const [remaining, setRemaining] = useState("");
  useEffect(() => {
    if (!expiresAt) return;
    const tick = () => {
      const ms = new Date(expiresAt).getTime() - Date.now();
      setRemaining(ms <= 0 ? "expired" : formatRemaining(ms));
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [expiresAt]);
  return remaining;
}

function formatRemaining(ms: number): string {
  const total = Math.floor(ms / 1000);
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  if (minutes > 0) return `${minutes}m ${String(seconds).padStart(2, "0")}s`;
  return `${seconds}s`;
}

export function LinkIdentities() {
  const [links, setLinks] = useState<UserLink[] | null>(null);
  const [error, setError] = useState("");
  const [generating, setGenerating] = useState(false);
  const [code, setCode] = useState<{ code: string; expires_at: string } | null>(null);
  const countdown = useCountdown(code?.expires_at ?? null);
  const [copied, setCopied] = useState(false);

  async function reload() {
    try {
      setLinks(await fetchMyLinks());
    } catch (err) {
      setError(grantsError(err));
    }
  }

  useEffect(() => {
    void reload();
  }, []);

  async function generate() {
    setGenerating(true);
    setError("");
    setCopied(false);
    try {
      setCode(await createLinkCode());
      await reload();
    } catch (err) {
      setError(grantsError(err));
    } finally {
      setGenerating(false);
    }
  }

  async function remove(id: string) {
    setError("");
    try {
      await unlink(id);
      await reload();
    } catch (err) {
      setError(grantsError(err));
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Chat identities</CardTitle>
        <CardDescription>
          Let an agent that talks to you in chat act for you there: generate a one-time code and
          send it to the agent in the chat. A link works only with the agent you gave the code to.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="space-y-2">
          <Label>New link code</Label>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              onClick={() => void generate()}
              disabled={generating}
            >
              {generating ? <RefreshCw className="animate-spin" /> : <Link2 />}
              {generating ? "Generating…" : "Generate code"}
            </Button>
            {code ? (
              <span className="text-muted-foreground text-sm" data-testid="link-code-countdown">
                Expires in {countdown}
              </span>
            ) : null}
          </div>
          {code ? (
            <div className="space-y-2" data-testid="link-code-box">
              <CopyBox label="Link code" value={code.code} />
              <div className="flex items-start gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label="Copy instructions"
                  onClick={() =>
                    copyToClipboard(
                      `Send this code to the agent in chat: ${code.code}. It expires ${formatDateTime(code.expires_at)}.`,
                    ).then(
                      () => setCopied(true),
                      () => setCopied(false),
                    )
                  }
                >
                  <Copy />
                  {copied ? "Copied" : "Copy instructions"}
                </Button>
                <p className="text-muted-foreground text-sm">
                  Send this code to the agent in chat. It works once and expires at{" "}
                  {formatDateTime(code.expires_at)}.
                </p>
              </div>
            </div>
          ) : null}
        </div>

        {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}

        <div>
          <Label>Linked systems</Label>
          {links === null ? (
            !error ? <LoadingState label="Loading links…" /> : null
          ) : links.length === 0 ? (
            <p className="text-muted-foreground text-sm">No chat identities linked yet.</p>
          ) : (
            <ul className="mt-2 divide-y rounded-md border">
              {links.map((link) => (
                <li
                  key={link.id}
                  data-testid={`link-${link.id}`}
                  className="flex items-center justify-between gap-3 px-3 py-2"
                >
                  <span className="min-w-0 text-sm">
                    <code className="bg-muted rounded px-1.5 py-0.5 text-xs break-all">
                      {link.system}:{link.external_id}
                    </code>
                    {link.agent_name ? (
                      <span
                        className="text-muted-foreground ml-2 text-xs"
                        data-testid={`link-agent-${link.id}`}
                      >
                        linked via {link.agent_name}
                      </span>
                    ) : null}
                    <span className="text-muted-foreground ml-2 text-xs">
                      linked {formatDateTime(link.created_at)}
                    </span>
                  </span>
                  <ConfirmButton
                    title="Unlink this chat identity?"
                    description={`The agent can no longer use ${link.system}:${link.external_id} to act for you.`}
                    confirmLabel="Unlink"
                    variant="ghost"
                    onConfirm={() => remove(link.id)}
                  >
                    <Trash2 />
                    Unlink
                  </ConfirmButton>
                </li>
              ))}
            </ul>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
