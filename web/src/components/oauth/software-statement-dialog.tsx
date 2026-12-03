import { useEffect, useState } from "react";
import { Check, Copy, FileKey2 } from "lucide-react";
import { api } from "@/lib/api";
import { copyToClipboard } from "@/lib/utils";
import type { AdminOAuthClient } from "@/components/oauth/types";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Spinner } from "@/components/ui/spinner";

interface SoftwareStatementResponse {
  software_statement: string;
  software_id: string;
}

export function SoftwareStatementDialog({
  open,
  onOpenChange,
  client,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  client: AdminOAuthClient | null;
}) {
  const [statement, setStatement] = useState("");
  const [generating, setGenerating] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setStatement("");
      setGenerating(false);
      setCopied(false);
      setError(null);
    }
  }, [open]);

  const generate = async () => {
    if (!client || generating) return;
    setGenerating(true);
    setError(null);
    try {
      const data = await api.post<SoftwareStatementResponse>(
        `/api/admin/oauth/clients/${client.id}/software-statement`,
      );
      setStatement(data.software_statement);
    } catch (generateError) {
      setError(
        generateError instanceof Error
          ? generateError.message
          : "Failed to generate software statement",
      );
    } finally {
      setGenerating(false);
    }
  };

  const copy = async () => {
    try {
      await copyToClipboard(statement);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <FileKey2 className="size-5" />
            Software Statement
          </DialogTitle>
          {client ? (
            <DialogDescription>for {client.name || "Unnamed Client"}</DialogDescription>
          ) : null}
        </DialogHeader>
        {statement ? (
          <div className="space-y-3">
            <p className="text-sm font-medium">Your signed software statement is ready:</p>
            <div className="flex items-start gap-2">
              <textarea
                readOnly
                rows={6}
                value={statement}
                aria-label="Software statement"
                className="border-input bg-muted/40 w-full rounded-md border p-2 font-mono text-xs"
              />
              <Button
                variant="outline"
                size="icon"
                onClick={copy}
                aria-label="Copy software statement"
              >
                {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
              </Button>
            </div>
            <p className="text-muted-foreground text-sm">
              This JWT contains your client metadata and is signed by the server. Store it securely
              and use it for dynamic client registration.
            </p>
          </div>
        ) : (
          <div className="space-y-3">
            <p className="text-sm">
              Generate a signed software statement (JWT) for this OAuth client. This can be used for
              Dynamic Client Registration (DCR) with other OAuth servers.
            </p>
            <div className="border-primary/20 bg-primary/5 space-y-1 rounded-md border p-3">
              <p className="text-sm font-medium">What is a Software Statement?</p>
              <p className="text-muted-foreground text-sm">
                A software statement is a JSON Web Token (JWT) that contains metadata about your
                OAuth client. It's signed by the authorization server and can be used to register
                your client with other OAuth servers automatically.
              </p>
            </div>
          </div>
        )}
        {error ? <p className="text-destructive text-sm">{error}</p> : null}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {statement ? "Done" : "Cancel"}
          </Button>
          {!statement ? (
            <Button onClick={generate} disabled={generating}>
              {generating ? <Spinner className="size-4" /> : null}
              {generating ? "Generating..." : "Generate Statement"}
            </Button>
          ) : null}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
