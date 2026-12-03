import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { Plus, Trash2 } from "lucide-react";
import type { OAuthClientFormValues } from "@/components/oauth/types";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";

const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export function isValidUrl(value: string): boolean {
  if (!value.trim()) return false;
  try {
    new URL(value);
    return true;
  } catch {
    return false;
  }
}

function splitList(value: string): string[] {
  return value
    .split(",")
    .map((entry) => entry.trim())
    .filter(Boolean);
}

function Section({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <section className="space-y-4">
      <div className="space-y-1">
        <h3 className="text-lg font-medium">{title}</h3>
        {description ? <p className="text-muted-foreground text-sm">{description}</p> : null}
      </div>
      {children}
    </section>
  );
}

export function OAuthClientForm({
  initialValues,
  submitLabel,
  busyLabel,
  submitting,
  error,
  errorTitle,
  onSubmit,
  onCancel,
}: {
  initialValues: OAuthClientFormValues;
  submitLabel: string;
  busyLabel: string;
  submitting: boolean;
  error?: string | null;
  errorTitle?: string;
  onSubmit: (values: OAuthClientFormValues) => void | Promise<void>;
  onCancel: () => void;
}) {
  const [clientName, setClientName] = useState(initialValues.client_name);
  const [authMethod, setAuthMethod] = useState(initialValues.token_endpoint_auth_method);
  const [redirectUris, setRedirectUris] = useState<string[]>(
    initialValues.redirect_uris.length > 0 ? initialValues.redirect_uris : [""],
  );
  const [grantTypes, setGrantTypes] = useState(initialValues.grant_types.join(", "));
  const [responseTypes, setResponseTypes] = useState(initialValues.response_types.join(", "));
  const [scope, setScope] = useState(initialValues.scope);
  const [clientUri, setClientUri] = useState(initialValues.client_uri);
  const [logoUri, setLogoUri] = useState(initialValues.logo_uri);
  const [contacts, setContacts] = useState<string[]>(
    initialValues.contacts.length > 0 ? initialValues.contacts : [],
  );
  const [tosUri, setTosUri] = useState(initialValues.tos_uri);
  const [policyUri, setPolicyUri] = useState(initialValues.policy_uri);
  const [softwareId, setSoftwareId] = useState(initialValues.software_id);
  const [softwareVersion, setSoftwareVersion] = useState(initialValues.software_version);
  const [validationError, setValidationError] = useState<string | null>(null);

  const redirectErrors = useMemo(
    () =>
      redirectUris.map((uri) =>
        uri.trim() !== "" && !isValidUrl(uri) ? "Please enter a valid URL" : "",
      ),
    [redirectUris],
  );
  const contactErrors = useMemo(
    () =>
      contacts.map((email) =>
        email.trim() !== "" && !EMAIL_PATTERN.test(email)
          ? "Please enter a valid email address"
          : "",
      ),
    [contacts],
  );

  const updateRedirect = (index: number, value: string) => {
    setRedirectUris((current) =>
      current.map((item, itemIndex) => (itemIndex === index ? value : item)),
    );
  };
  const updateContact = (index: number, value: string) => {
    setContacts((current) =>
      current.map((item, itemIndex) => (itemIndex === index ? value : item)),
    );
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setValidationError(null);
    const cleanRedirects = redirectUris.map((uri) => uri.trim()).filter(Boolean);
    const cleanContacts = contacts.map((email) => email.trim()).filter(Boolean);

    if (cleanRedirects.length === 0) {
      setValidationError("At least one redirect URI is required");
      return;
    }
    if (cleanRedirects.some((uri) => !isValidUrl(uri))) {
      setValidationError("All redirect URIs must be valid URLs");
      return;
    }
    if (clientUri.trim() && !isValidUrl(clientUri)) {
      setValidationError("Client URI must be a valid URL");
      return;
    }
    if (logoUri.trim() && !isValidUrl(logoUri)) {
      setValidationError("Logo URI must be a valid URL");
      return;
    }
    if (cleanContacts.some((email) => !EMAIL_PATTERN.test(email))) {
      setValidationError("All contacts must be valid email addresses");
      return;
    }
    if (tosUri.trim() && !isValidUrl(tosUri)) {
      setValidationError("Terms of Service URI must be a valid URL");
      return;
    }
    if (policyUri.trim() && !isValidUrl(policyUri)) {
      setValidationError("Privacy Policy URI must be a valid URL");
      return;
    }

    await onSubmit({
      client_name: clientName.trim(),
      token_endpoint_auth_method: authMethod,
      redirect_uris: cleanRedirects,
      grant_types: splitList(grantTypes),
      response_types: splitList(responseTypes),
      scope: scope.trim(),
      client_uri: clientUri.trim(),
      logo_uri: logoUri.trim(),
      contacts: cleanContacts,
      tos_uri: tosUri.trim(),
      policy_uri: policyUri.trim(),
      software_id: softwareId.trim(),
      software_version: softwareVersion.trim(),
    });
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle>Client Configuration</CardTitle>
        <CardDescription>Configure the OAuth 2.1 client application details.</CardDescription>
      </CardHeader>
      <CardContent>
        {error ? (
          <div
            className="border-destructive/20 bg-destructive/15 mb-6 rounded-md border p-3"
            role="alert"
          >
            {errorTitle ? (
              <p className="text-destructive mb-1 text-sm font-medium">{errorTitle}</p>
            ) : null}
            <p className="text-destructive text-sm">{error}</p>
          </div>
        ) : null}
        <form className="space-y-8" onSubmit={handleSubmit} noValidate>
          <Section title="Basic Information">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="client_name">Client Name *</Label>
                <Input
                  id="client_name"
                  name="client_name"
                  value={clientName}
                  onChange={(event) => setClientName(event.target.value)}
                  placeholder="My Application"
                  required
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="token_endpoint_auth_method">Token Endpoint Auth Method</Label>
                <Select
                  id="token_endpoint_auth_method"
                  name="token_endpoint_auth_method"
                  value={authMethod}
                  onChange={(event) => setAuthMethod(event.target.value)}
                >
                  <option value="client_secret_post">Client Secret POST</option>
                  <option value="client_secret_basic">Client Secret Basic</option>
                  <option value="none">None (PKCE)</option>
                </Select>
                <p className="text-muted-foreground text-sm">
                  How the client authenticates with the token endpoint
                </p>
              </div>
            </div>
          </Section>

          <Section
            title="Redirect URIs *"
            description="Where users will be redirected after authorization"
          >
            <div className="space-y-2">
              {redirectUris.map((uri, index) => (
                <div key={index} className="space-y-1">
                  <div className="flex items-center gap-2">
                    <Input
                      value={uri}
                      onChange={(event) => updateRedirect(index, event.target.value)}
                      placeholder="https://example.com/callback"
                      aria-label={`Redirect URI ${index + 1}`}
                      aria-invalid={Boolean(redirectErrors[index])}
                      className={redirectErrors[index] ? "border-destructive" : undefined}
                    />
                    {redirectUris.length > 1 ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={`Remove redirect URI ${index + 1}`}
                        onClick={() =>
                          setRedirectUris((current) =>
                            current.filter((_, itemIndex) => itemIndex !== index),
                          )
                        }
                      >
                        <Trash2 className="size-4" />
                      </Button>
                    ) : null}
                  </div>
                  {redirectErrors[index] ? (
                    <p className="text-destructive text-sm">{redirectErrors[index]}</p>
                  ) : null}
                </div>
              ))}
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setRedirectUris((current) => [...current, ""])}
              >
                <Plus className="size-4" />
                Add Redirect URI
              </Button>
            </div>
          </Section>

          <Section title="OAuth Flow">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="grant_types">Grant Types</Label>
                <Input
                  id="grant_types"
                  value={grantTypes}
                  onChange={(event) => setGrantTypes(event.target.value)}
                  placeholder="authorization_code, refresh_token"
                />
                <p className="text-muted-foreground text-sm">Comma-separated OAuth grant types</p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="response_types">Response Types</Label>
                <Input
                  id="response_types"
                  value={responseTypes}
                  onChange={(event) => setResponseTypes(event.target.value)}
                  placeholder="code"
                />
                <p className="text-muted-foreground text-sm">
                  Comma-separated OAuth response types
                </p>
              </div>
              <div className="space-y-2 md:col-span-2">
                <Label htmlFor="scope">Scope</Label>
                <Input
                  id="scope"
                  value={scope}
                  onChange={(event) => setScope(event.target.value)}
                  placeholder="openid profile"
                />
                <p className="text-muted-foreground text-sm">Optional space-separated scopes</p>
              </div>
            </div>
          </Section>

          <Section title="Application URLs">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="client_uri">Client URI</Label>
                <Input
                  id="client_uri"
                  type="url"
                  value={clientUri}
                  onChange={(event) => setClientUri(event.target.value)}
                  placeholder="https://example.com"
                />
                <p className="text-muted-foreground text-sm">
                  Main website URL for your application
                </p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="logo_uri">Logo URI</Label>
                <Input
                  id="logo_uri"
                  type="url"
                  value={logoUri}
                  onChange={(event) => setLogoUri(event.target.value)}
                  placeholder="https://example.com/logo.png"
                />
                <p className="text-muted-foreground text-sm">Logo displayed during authorization</p>
              </div>
            </div>
          </Section>

          <Section title="Contact Emails" description="Email addresses for support and contact">
            <div className="space-y-2">
              {contacts.map((email, index) => (
                <div key={index} className="space-y-1">
                  <div className="flex items-center gap-2">
                    <Input
                      type="email"
                      value={email}
                      onChange={(event) => updateContact(index, event.target.value)}
                      placeholder="admin@example.com"
                      aria-label={`Contact email ${index + 1}`}
                      aria-invalid={Boolean(contactErrors[index])}
                      className={contactErrors[index] ? "border-destructive" : undefined}
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={`Remove contact email ${index + 1}`}
                      onClick={() =>
                        setContacts((current) =>
                          current.filter((_, itemIndex) => itemIndex !== index),
                        )
                      }
                    >
                      <Trash2 className="size-4" />
                    </Button>
                  </div>
                  {contactErrors[index] ? (
                    <p className="text-destructive text-sm">{contactErrors[index]}</p>
                  ) : null}
                </div>
              ))}
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => setContacts((current) => [...current, ""])}
              >
                <Plus className="size-4" />
                Add Contact
              </Button>
            </div>
          </Section>

          <Section title="Legal Information">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="tos_uri">Terms of Service URI</Label>
                <Input
                  id="tos_uri"
                  type="url"
                  value={tosUri}
                  onChange={(event) => setTosUri(event.target.value)}
                  placeholder="https://example.com/terms"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="policy_uri">Privacy Policy URI</Label>
                <Input
                  id="policy_uri"
                  type="url"
                  value={policyUri}
                  onChange={(event) => setPolicyUri(event.target.value)}
                  placeholder="https://example.com/privacy"
                />
              </div>
            </div>
          </Section>

          <Section title="Software Information">
            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="software_id">Software ID</Label>
                <Input
                  id="software_id"
                  value={softwareId}
                  onChange={(event) => setSoftwareId(event.target.value)}
                  placeholder="my-application"
                />
                <p className="text-muted-foreground text-sm">Unique identifier for your software</p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="software_version">Software Version</Label>
                <Input
                  id="software_version"
                  value={softwareVersion}
                  onChange={(event) => setSoftwareVersion(event.target.value)}
                  placeholder="1.0.0"
                />
                <p className="text-muted-foreground text-sm">Current version of your software</p>
              </div>
            </div>
          </Section>

          {validationError ? (
            <div
              className="border-destructive/20 bg-destructive/15 rounded-md border p-3"
              role="alert"
            >
              <p className="text-destructive text-sm">{validationError}</p>
            </div>
          ) : null}

          <div className="flex gap-3 pt-2">
            <Button type="submit" disabled={submitting}>
              {submitting ? <Spinner className="size-4" /> : null}
              {submitting ? busyLabel : submitLabel}
            </Button>
            <Button type="button" variant="outline" onClick={onCancel} disabled={submitting}>
              Cancel
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
