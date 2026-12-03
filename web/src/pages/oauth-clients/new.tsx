import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ArrowLeft } from "lucide-react";
import { api } from "@/lib/api";
import { useAuth } from "@/contexts/auth";
import { useOAuthClientCredentials } from "@/contexts/oauth-credentials";
import { emptyOAuthClientForm, type OAuthClientFormValues } from "@/components/oauth/types";
import { OAuthClientForm } from "@/components/oauth/client-form";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";

interface CreateClientResponse {
  id: string;
  client_id: string;
  client_secret?: string;
  clientSecret?: string;
}

export default function OAuthClientsNewPage() {
  const navigate = useNavigate();
  const { user } = useAuth();
  const { setClientSecret } = useOAuthClientCredentials();
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (values: OAuthClientFormValues) => {
    setSubmitting(true);
    setError(null);
    try {
      const data = await api.post<CreateClientResponse>("/api/admin/oauth/clients", {
        ...values,
        owner_email: user?.email ?? "",
      });
      const secret = data.client_secret ?? data.clientSecret;
      if (secret) {
        setClientSecret(secret);
      }
      navigate("/admin/oauth/clients");
    } catch (submitError) {
      setError(
        submitError instanceof Error ? submitError.message : "Failed to create OAuth client",
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <PageContainer>
      <Button variant="ghost" size="sm" asChild className="self-start">
        <Link to="/admin/oauth/clients">
          <ArrowLeft className="size-4" />
          Back to OAuth Clients
        </Link>
      </Button>
      <PageHeader
        title="Create OAuth Client"
        description="Register a new OAuth 2.1 client application for API access. Configure redirect URIs, authentication methods, and application metadata."
      />

      <OAuthClientForm
        initialValues={emptyOAuthClientForm()}
        submitLabel="Create Client"
        busyLabel="Creating..."
        submitting={submitting}
        error={error}
        errorTitle="Error creating OAuth client"
        onSubmit={submit}
        onCancel={() => navigate("/admin/oauth/clients")}
      />

      <div className="rounded-lg border border-blue-200 bg-blue-50 p-4 text-sm">
        <h2 className="mb-2 font-semibold text-blue-900">OAuth Client Information</h2>
        <ul className="space-y-2 text-blue-900/90">
          <li>
            <strong>Redirect URIs:</strong>{" "}
            <span className="text-blue-900/70">
              These are the URLs where users will be redirected after authorization. They must match
              exactly what your application uses.
            </span>
          </li>
          <li>
            <strong>Authentication Methods:</strong>{" "}
            <span className="text-blue-900/70">Choose how your client will authenticate:</span>
            <ul className="mt-1 ml-4 list-disc space-y-1 text-blue-900/70">
              <li>
                <strong>Client Secret POST:</strong> Send credentials in request body (recommended)
              </li>
              <li>
                <strong>Client Secret Basic:</strong> Send credentials in HTTP Basic auth header
              </li>
              <li>
                <strong>None (PKCE):</strong> Use PKCE for public clients without secrets
              </li>
            </ul>
          </li>
          <li>
            <strong>Client Secret:</strong>{" "}
            <span className="text-blue-900/70">
              After creation, you'll receive a client secret that must be stored securely. It will
              only be shown once.
            </span>
          </li>
        </ul>
      </div>
    </PageContainer>
  );
}
