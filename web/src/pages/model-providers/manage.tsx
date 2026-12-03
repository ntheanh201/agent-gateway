import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { AlertCircle, Loader2, Pencil, Plus, ShieldAlert, Trash2 } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { PageContainer } from "@/components/common/page-header";
import {
  MODEL_LABELS,
  ModelProviderForm,
  PROVIDER_TYPE_LABELS,
} from "@/components/model-providers/provider-form";
import { useAuth } from "@/contexts/auth";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { api } from "@/lib/api";
import type { ModelProvider } from "@/lib/types";

function formatDate(value?: string | null): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleDateString();
}

export default function ModelProvidersManagePage() {
  const { loading: authLoading } = useAuth();
  const { loading: rbacLoading, hasCapability } = useRBAC();
  const allowed = hasCapability(CAPABILITIES.MANAGE_MODEL_PROVIDERS);

  const [providers, setProviders] = useState<ModelProvider[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [editing, setEditing] = useState<ModelProvider | null>(null);
  const [deleting, setDeleting] = useState<ModelProvider | null>(null);

  const fetchProviders = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const response = await api.get<{ providers: ModelProvider[] }>("/api/model-providers");
      setProviders(response.providers ?? []);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Failed to load model providers");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (authLoading || rbacLoading || !allowed) {
      if (!allowed && !authLoading && !rbacLoading) setLoading(false);
      return;
    }
    void fetchProviders();
  }, [authLoading, rbacLoading, allowed, fetchProviders]);

  const handleDelete = async () => {
    if (!deleting) return;
    try {
      await api.del(`/api/model-providers/${deleting.id}`);
      setDeleting(null);
      await fetchProviders();
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Failed to delete model provider");
    }
  };

  if (authLoading || rbacLoading) {
    return (
      <PageContainer>
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Loader2 className="size-5 animate-spin" />
          Loading...
        </div>
      </PageContainer>
    );
  }

  if (!allowed) {
    return (
      <PageContainer>
        <div className="flex flex-col items-center justify-center gap-3 py-20 text-center">
          <div className="bg-muted text-muted-foreground flex size-12 items-center justify-center rounded-full">
            <ShieldAlert className="size-6" />
          </div>
          <h3 className="text-lg font-semibold">Access Denied</h3>
          <p className="text-muted-foreground text-sm">
            You don&apos;t have permission to manage model providers.
          </p>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <h2 className="text-2xl font-bold tracking-tight">Model Providers</h2>
        <Button asChild>
          <Link to="/model-providers/create">
            <Plus className="size-4" />
            Add Provider
          </Link>
        </Button>
      </div>

      {loading ? (
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Loader2 className="size-5 animate-spin" />
          Loading providers...
        </div>
      ) : (
        <div className="space-y-4">
          {error ? (
            <Alert variant="destructive">
              <AlertCircle className="size-4" />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}

          {!error && providers.length === 0 ? (
            <Card>
              <CardContent className="flex flex-col items-center gap-3 py-10 text-center">
                <p className="text-muted-foreground text-sm">No model providers configured yet.</p>
                <Button asChild>
                  <Link to="/model-providers/create">
                    <Plus className="size-4" />
                    Add Your First Provider
                  </Link>
                </Button>
              </CardContent>
            </Card>
          ) : (
            <Card>
              <CardHeader>
                <CardTitle>Configured Providers</CardTitle>
                <CardDescription>
                  Manage the AI model providers available to your profiles and tasks.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Name</TableHead>
                      <TableHead>Type</TableHead>
                      <TableHead>Model</TableHead>
                      <TableHead>Base URL</TableHead>
                      <TableHead>Max Tokens</TableHead>
                      <TableHead>Created</TableHead>
                      <TableHead className="text-right">Actions</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {providers.map((provider) => {
                      const modified =
                        provider.modified_at && provider.modified_at !== provider.created_at;
                      return (
                        <TableRow key={provider.id}>
                          <TableCell className="font-medium">{provider.name}</TableCell>
                          <TableCell>
                            <Badge variant="outline">
                              {PROVIDER_TYPE_LABELS[provider.provider_type]}
                            </Badge>
                          </TableCell>
                          <TableCell>
                            <Badge variant="secondary">
                              {provider.settings?.model
                                ? (MODEL_LABELS[provider.settings.model] ?? provider.settings.model)
                                : "—"}
                            </Badge>
                          </TableCell>
                          <TableCell className="text-muted-foreground max-w-[220px] truncate text-xs">
                            {provider.base_url || "Default endpoint"}
                          </TableCell>
                          <TableCell className="text-muted-foreground text-xs">
                            {typeof provider.settings?.max_tokens === "number"
                              ? provider.settings.max_tokens
                              : "—"}
                          </TableCell>
                          <TableCell className="text-muted-foreground text-xs">
                            <div>{formatDate(provider.created_at)}</div>
                            {modified ? (
                              <div>Modified: {formatDate(provider.modified_at)}</div>
                            ) : null}
                          </TableCell>
                          <TableCell className="text-right">
                            <div className="flex justify-end gap-1">
                              <Button
                                variant="ghost"
                                size="icon"
                                aria-label={`Edit ${provider.name}`}
                                onClick={() => setEditing(provider)}
                              >
                                <Pencil className="size-4" />
                              </Button>
                              <Button
                                variant="ghost"
                                size="icon"
                                aria-label={`Delete ${provider.name}`}
                                onClick={() => setDeleting(provider)}
                              >
                                <Trash2 className="text-destructive size-4" />
                              </Button>
                            </div>
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </CardContent>
            </Card>
          )}
        </div>
      )}

      <Dialog open={editing !== null} onOpenChange={(open) => !open && setEditing(null)}>
        <DialogContent className="max-h-[85vh] max-w-lg overflow-y-auto">
          {editing ? (
            <>
              <DialogHeader>
                <DialogTitle>Edit Model Provider</DialogTitle>
                <DialogDescription>Update your model provider configuration.</DialogDescription>
              </DialogHeader>
              <ModelProviderForm
                key={editing.id}
                provider={editing}
                onCancel={() => setEditing(null)}
                onSuccess={() => {
                  setEditing(null);
                  void fetchProviders();
                }}
              />
            </>
          ) : null}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null);
        }}
        title="Delete Model Provider"
        description={
          deleting
            ? `Are you sure you want to delete "${deleting.name}"? This action cannot be undone.`
            : undefined
        }
        confirmLabel="Delete"
        destructive
        onConfirm={handleDelete}
      />
    </PageContainer>
  );
}
