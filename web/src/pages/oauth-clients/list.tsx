import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { Copy, FileKey2, Globe, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import { copyToClipboard } from "@/lib/utils";
import { useOAuthClientCredentials } from "@/contexts/oauth-credentials";
import type { AdminOAuthClient } from "@/components/oauth/types";
import { SoftwareStatementDialog } from "@/components/oauth/software-statement-dialog";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";

export default function OAuthClientsListPage() {
  const { clientSecret, setClientSecret } = useOAuthClientCredentials();
  const [clients, setClients] = useState<AdminOAuthClient[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [statementClient, setStatementClient] = useState<AdminOAuthClient | null>(null);
  const [copied, setCopied] = useState(false);

  const loadClients = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const data = await api.get<{ clients: AdminOAuthClient[] }>("/api/admin/oauth/clients");
      setClients(data.clients ?? []);
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : "Failed to load OAuth clients");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadClients();
  }, [loadClients]);

  const removeClient = async (client: AdminOAuthClient) => {
    setDeletingId(client.id);
    setError(null);
    try {
      await api.del(`/api/admin/oauth/clients/${client.id}`);
      setClients((current) => current.filter((item) => item.id !== client.id));
    } catch (deleteError) {
      setError(
        deleteError instanceof Error ? deleteError.message : "Failed to delete OAuth client",
      );
    } finally {
      setDeletingId(null);
    }
  };

  const copySecret = async () => {
    if (!clientSecret) return;
    try {
      await copyToClipboard(clientSecret);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };

  return (
    <PageContainer>
      <PageHeader
        title="OAuth Clients"
        description="Manage OAuth 2.1 client applications registered with the platform"
        actions={
          <>
            <Button variant="outline" onClick={() => void loadClients()} disabled={loading}>
              <RefreshCw className="size-4" />
              Refresh
            </Button>
            <Button asChild>
              <Link to="/admin/oauth/clients/new">
                <Plus className="size-4" />
                Create OAuth Client
              </Link>
            </Button>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void loadClients()} /> : null}

      {clientSecret ? (
        <div className="rounded-md border border-green-200 bg-green-50 p-4">
          <p className="mb-2 text-sm font-medium text-green-800">
            Please copy the following secret to a secure location. We will not display it again.
          </p>
          <div className="flex items-center gap-2">
            <Input
              readOnly
              type="password"
              value={clientSecret}
              aria-label="Client secret"
              className="font-mono"
            />
            <Button variant="outline" size="sm" onClick={copySecret}>
              <Copy className="size-4" />
              {copied ? "Copied" : "Copy"}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setClientSecret(null)}>
              Dismiss
            </Button>
          </div>
        </div>
      ) : null}

      {loading && clients.length === 0 ? (
        <LoadingState label="Loading OAuth clients..." />
      ) : clients.length === 0 ? (
        <EmptyState
          icon={FileKey2}
          title="No OAuth clients configured"
          description="Create an OAuth client to allow an application to access your MCP profiles."
          action={
            <Button asChild>
              <Link to="/admin/oauth/clients/new">
                <Plus className="size-4" />
                Create OAuth Client
              </Link>
            </Button>
          }
        />
      ) : (
        <div className="grid grid-cols-1 gap-4">
          {clients.map((client) => (
            <Card key={client.id} className="gap-3">
              <CardHeader className="flex-row flex-wrap items-start justify-between gap-3">
                <div className="space-y-1">
                  <CardTitle className="text-lg">{client.name || "Unnamed Client"}</CardTitle>
                  <p className="text-muted-foreground font-mono text-xs">
                    Client ID: {client.clientId}
                  </p>
                </div>
                <div className="flex items-center gap-1">
                  <Button variant="ghost" size="icon" asChild aria-label="Edit OAuth client">
                    <Link to={`/admin/oauth/clients/${client.id}/edit`}>
                      <Pencil className="size-4" />
                    </Link>
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label="Create software statement"
                    onClick={() => setStatementClient(client)}
                  >
                    <FileKey2 className="size-4" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label="Delete OAuth client"
                    onClick={() => void removeClient(client)}
                    disabled={deletingId === client.id}
                  >
                    {deletingId === client.id ? (
                      <Spinner className="size-4" />
                    ) : (
                      <Trash2 className="text-destructive size-4" />
                    )}
                  </Button>
                </div>
              </CardHeader>
              <CardContent className="space-y-2 text-sm">
                {client.clientUri ? (
                  <a
                    href={client.clientUri}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-primary flex items-center gap-1 hover:underline"
                  >
                    <Globe className="size-3.5" />
                    {client.clientUri}
                  </a>
                ) : null}
                <p className="text-muted-foreground">
                  Created:{" "}
                  {client.createdAt
                    ? new Date(client.createdAt).toLocaleDateString("en-US", {
                        year: "numeric",
                        month: "short",
                        day: "numeric",
                      })
                    : "—"}
                </p>
                {client.ownerEmail ? (
                  <p className="text-muted-foreground">Owner: {client.ownerEmail}</p>
                ) : null}
                <p className="text-muted-foreground">
                  Authorizations: {client.authorizationCount ?? 0} | Active Tokens:{" "}
                  {client.activeTokenCount ?? 0}
                </p>
                {client.redirectUris && client.redirectUris.length > 0 ? (
                  <div className="space-y-1">
                    <p className="text-muted-foreground text-xs font-medium">Redirect URIs:</p>
                    <ul className="space-y-0.5">
                      {client.redirectUris.map((uri) => (
                        <li key={uri} className="text-muted-foreground font-mono text-xs break-all">
                          {uri}
                        </li>
                      ))}
                    </ul>
                  </div>
                ) : null}
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <SoftwareStatementDialog
        open={statementClient !== null}
        onOpenChange={(open) => {
          if (!open) setStatementClient(null);
        }}
        client={statementClient}
      />
    </PageContainer>
  );
}
