import { useState, type FormEvent } from "react";
import { AlertTriangle, Check, KeyRound, Loader2, Plus } from "lucide-react";
import { useNavigate } from "react-router-dom";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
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
import { PageContainer } from "@/components/common/page-header";
import { CopyButton, Switch } from "@/components/tasks/ui";
import { api } from "@/lib/api";
import type { ApiKey } from "@/lib/types";

interface FormErrors {
  name?: string;
  expirationDate?: string;
  api?: string;
}

export default function ApiKeysCreatePage() {
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<{ read: boolean; write: boolean }>({
    read: true,
    write: false,
  });
  const [expirationDate, setExpirationDate] = useState("");
  const [neverExpires, setNeverExpires] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errors, setErrors] = useState<FormErrors>({});
  const [successOpen, setSuccessOpen] = useState(false);
  const [apiKey, setApiKey] = useState<ApiKey | null>(null);

  const toggleScope = (scope: "read" | "write", checked: boolean) => {
    setScopes((previous) => ({ ...previous, [scope]: checked }));
  };

  const validate = (): FormErrors => {
    const next: FormErrors = {};
    if (!name.trim()) next.name = "API Key name is required";
    if (!neverExpires) {
      if (!expirationDate) {
        next.expirationDate = "Expiration date is required when not set to never expire";
      } else {
        const expiry = new Date(expirationDate);
        if (Number.isNaN(expiry.getTime()) || expiry.getTime() <= Date.now()) {
          next.expirationDate = "Expiration date must be in the future";
        }
      }
    }
    return next;
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const nextErrors = validate();
    setErrors(nextErrors);
    if (nextErrors.name || nextErrors.expirationDate) return;

    const selectedScopes = Object.entries(scopes)
      .filter(([, enabled]) => enabled)
      .map(([scope]) => scope);

    setSubmitting(true);
    try {
      const response = await api.post<{ api_key: ApiKey }>("/api/api-keys", {
        name: name.trim(),
        scopes: selectedScopes,
        expires_at: neverExpires || !expirationDate ? null : new Date(expirationDate).toISOString(),
      });
      setApiKey(response.api_key);
      setSuccessOpen(true);
    } catch (caught) {
      setErrors((previous) => ({
        ...previous,
        api: caught instanceof Error ? caught.message : "Failed to create API key",
      }));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <PageContainer>
      <div className="space-y-1">
        <h1 className="text-2xl font-semibold tracking-tight">Create API Key</h1>
        <p className="text-muted-foreground text-sm">
          Generate a new API key for accessing your MCP Relay profiles from AI apps.
        </p>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>API Key Details</CardTitle>
          <CardDescription>
            Provide a name and expiration settings for your new API key.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-6" onSubmit={(event) => void handleSubmit(event)}>
            <div className="space-y-2">
              <Label htmlFor="name">API Key Name</Label>
              <Input
                id="name"
                value={name}
                placeholder="e.g., Production API Key"
                aria-invalid={Boolean(errors.name)}
                onChange={(event) => {
                  setName(event.target.value);
                  if (errors.name) setErrors((previous) => ({ ...previous, name: undefined }));
                }}
              />
              {errors.name ? <p className="text-destructive text-sm">{errors.name}</p> : null}
            </div>

            <div className="space-y-2">
              <Label>Scopes</Label>
              <div className="flex flex-wrap gap-6">
                <div className="flex items-center gap-2">
                  <Checkbox
                    id="scope-read"
                    aria-label="Read"
                    checked={scopes.read}
                    onCheckedChange={(checked) => toggleScope("read", checked === true)}
                  />
                  <Label htmlFor="scope-read" className="font-normal">
                    Read
                  </Label>
                </div>
                <div className="flex items-center gap-2">
                  <Checkbox
                    id="scope-write"
                    aria-label="Write"
                    checked={scopes.write}
                    onCheckedChange={(checked) => toggleScope("write", checked === true)}
                  />
                  <Label htmlFor="scope-write" className="font-normal">
                    Write
                  </Label>
                </div>
              </div>
              <p className="text-muted-foreground text-xs">
                Read keys can access data; write keys can also create and modify resources.
              </p>
            </div>

            <div className="space-y-3">
              <div className="flex items-center justify-between gap-4">
                <div className="space-y-1">
                  <Label htmlFor="neverExpires">Never expires</Label>
                  <p className="text-muted-foreground text-xs">
                    Leave enabled if this key should not expire automatically.
                  </p>
                </div>
                <Switch
                  id="neverExpires"
                  checked={neverExpires}
                  onCheckedChange={(checked) => {
                    setNeverExpires(checked);
                    if (checked)
                      setErrors((previous) => ({ ...previous, expirationDate: undefined }));
                  }}
                  aria-label="Never expires"
                />
              </div>

              {!neverExpires ? (
                <div className="space-y-2">
                  <Label htmlFor="expirationDate">Expiration Date</Label>
                  <Input
                    id="expirationDate"
                    type="datetime-local"
                    value={expirationDate}
                    aria-invalid={Boolean(errors.expirationDate)}
                    onChange={(event) => {
                      setExpirationDate(event.target.value);
                      if (errors.expirationDate) {
                        setErrors((previous) => ({ ...previous, expirationDate: undefined }));
                      }
                    }}
                  />
                  {errors.expirationDate ? (
                    <p className="text-destructive text-sm">{errors.expirationDate}</p>
                  ) : null}
                </div>
              ) : null}
            </div>

            {errors.api ? (
              <Alert variant="destructive">
                <AlertTriangle className="size-4" />
                <AlertDescription>{errors.api}</AlertDescription>
              </Alert>
            ) : null}

            <div>
              <Button type="submit" disabled={submitting}>
                {submitting ? (
                  <Loader2 className="size-4 animate-spin" />
                ) : (
                  <Plus className="size-4" />
                )}
                {submitting ? "Creating..." : "Create API Key"}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      <Dialog open={successOpen} onOpenChange={setSuccessOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Check className="size-5" />
              API Key Created Successfully
            </DialogTitle>
            <DialogDescription>
              This is your new API key. Copy it now - you won&apos;t be able to see it again.
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-2">
            <Label htmlFor="new-api-key" className="sr-only">
              API Key
            </Label>
            <div className="flex items-center gap-2">
              <Input
                id="new-api-key"
                readOnly
                value={apiKey?.key ?? ""}
                className="font-mono text-xs"
              />
              <CopyButton value={apiKey?.key ?? ""} label="" />
            </div>
            <div className="bg-muted/60 flex items-start gap-2 rounded-md p-3 text-xs">
              <KeyRound className="mt-0.5 size-4 shrink-0" />
              <span>
                Store this key securely. It cannot be shown again after you close this dialog.
              </span>
            </div>
          </div>

          <DialogFooter className="sm:justify-start">
            <Button
              variant="secondary"
              onClick={() => {
                setSuccessOpen(false);
                navigate("/api-keys/manage");
              }}
            >
              Continue to Manage API Keys
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
