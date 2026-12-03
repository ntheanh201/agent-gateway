import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ArrowLeft } from "lucide-react";
import { api } from "@/lib/api";
import type { AdminOAuthClient, OAuthClientFormValues } from "@/components/oauth/types";
import { OAuthClientForm } from "@/components/oauth/client-form";
import {
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";

function toFormValues(client: AdminOAuthClient): OAuthClientFormValues {
  return {
    client_name: client.name ?? "",
    token_endpoint_auth_method: client.tokenEndpointAuthMethod || "client_secret_post",
    redirect_uris:
      client.redirectUris && client.redirectUris.length > 0 ? client.redirectUris : [""],
    grant_types:
      client.grantTypes && client.grantTypes.length > 0
        ? client.grantTypes
        : ["authorization_code", "refresh_token"],
    response_types:
      client.responseTypes && client.responseTypes.length > 0 ? client.responseTypes : ["code"],
    scope: client.scope ?? "",
    client_uri: client.clientUri ?? "",
    logo_uri: client.logoUri ?? "",
    contacts: client.contacts ?? [],
    tos_uri: client.tosUri ?? "",
    policy_uri: client.policyUri ?? "",
    software_id: client.softwareId ?? "",
    software_version: client.softwareVersion ?? "",
  };
}

export default function OAuthClientsEditPage() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const [client, setClient] = useState<AdminOAuthClient | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [updateError, setUpdateError] = useState<string | null>(null);

  const loadClient = useCallback(async () => {
    if (!id) return;
    setLoading(true);
    setLoadError(null);
    try {
      const data = await api.get<AdminOAuthClient>(`/api/admin/oauth/clients/${id}`);
      setClient(data);
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "OAuth client not found");
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => {
    if (!id) {
      setLoading(false);
      return;
    }
    void loadClient();
  }, [id, loadClient]);

  const initialValues = useMemo(() => (client ? toFormValues(client) : null), [client]);

  const submit = async (values: OAuthClientFormValues) => {
    if (!id) return;
    setSubmitting(true);
    setUpdateError(null);
    try {
      await api.put(`/api/admin/oauth/clients/${id}`, values);
      navigate("/admin/oauth/clients");
    } catch (error) {
      setUpdateError(error instanceof Error ? error.message : "Failed to update OAuth client");
    } finally {
      setSubmitting(false);
    }
  };

  if (!id) {
    return (
      <PageContainer>
        <ErrorAlert message="Client ID is required" />
      </PageContainer>
    );
  }

  if (loading) {
    return (
      <PageContainer>
        <LoadingState label="Loading OAuth client..." />
      </PageContainer>
    );
  }

  if (loadError || !client || !initialValues) {
    return (
      <PageContainer>
        <Button variant="ghost" size="sm" asChild className="self-start">
          <Link to="/admin/oauth/clients">
            <ArrowLeft className="size-4" />
            Back to OAuth Clients
          </Link>
        </Button>
        <div className="border-destructive/20 bg-destructive/15 rounded-md border p-4" role="alert">
          <p className="text-destructive mb-1 text-sm font-medium">Error loading OAuth client</p>
          <p className="text-destructive text-sm">{loadError ?? "OAuth client not found"}</p>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <Button variant="ghost" size="sm" asChild className="self-start">
        <Link to="/admin/oauth/clients">
          <ArrowLeft className="size-4" />
          Back to OAuth Clients
        </Link>
      </Button>
      <PageHeader
        title="Edit OAuth Client"
        description="Update the configuration for your OAuth 2.1 client application."
      >
        <span className="bg-muted text-muted-foreground w-fit rounded-full px-3 py-1 font-mono text-xs">
          Client ID: {client.clientId}
        </span>
      </PageHeader>

      <OAuthClientForm
        initialValues={initialValues}
        submitLabel="Update Client"
        busyLabel="Updating..."
        submitting={submitting}
        error={updateError}
        errorTitle="Error updating OAuth client"
        onSubmit={submit}
        onCancel={() => navigate("/admin/oauth/clients")}
      />

      <Card>
        <CardHeader>
          <CardTitle>Client Statistics</CardTitle>
        </CardHeader>
        <CardContent className="space-y-2 text-sm">
          <div className="flex justify-between gap-4">
            <span className="text-muted-foreground">Created:</span>
            <span>{client.createdAt ? new Date(client.createdAt).toLocaleDateString() : "—"}</span>
          </div>
          <div className="flex justify-between gap-4">
            <span className="text-muted-foreground">Authorizations:</span>
            <span>{client.authorizationCount ?? 0}</span>
          </div>
          <div className="flex justify-between gap-4">
            <span className="text-muted-foreground">Active Tokens:</span>
            <span>{client.activeTokenCount ?? 0}</span>
          </div>
          {client.ownerEmail ? (
            <div className="flex justify-between gap-4 border-t pt-2">
              <span className="text-muted-foreground">Owner:</span>
              <span>{client.ownerEmail}</span>
            </div>
          ) : null}
          {(client.authorizationCount ?? 0) > 0 ? (
            <div className="mt-3 rounded-md border border-yellow-200 bg-yellow-50 p-3">
              <p className="font-medium text-yellow-800">Active Authorizations</p>
              <p className="text-sm text-yellow-800/80">
                This client has {client.authorizationCount} active authorization(s). Changes to
                redirect URIs may affect existing integrations.
              </p>
            </div>
          ) : null}
        </CardContent>
      </Card>
    </PageContainer>
  );
}
