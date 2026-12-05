import { Fragment, useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import {
  Check,
  CheckCircle2,
  Clock,
  Copy,
  Eye,
  EyeOff,
  FileText,
  Loader2,
  Plus,
  Server as ServerIcon,
  Shield,
  Terminal,
  Trash2,
  TriangleAlert,
  Upload,
  XCircle,
} from "lucide-react";
import { api } from "@/lib/api";
import { copyToClipboard, parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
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
import { Select } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Switch } from "@/components/servers/switch";
import { ToolSelector, type ToolSelectorTool } from "@/components/servers/tool-selector";
import { discoverOAuthSettings } from "@/components/servers/oauth-discovery";
import type { McpServer, ToolMetadata } from "@/lib/types";

type AuthType = "none" | "oauth" | "apikey";
type NameStatus = "idle" | "checking" | "valid" | "invalid";
type TestStatus = "idle" | "success" | "error";

interface TestState {
  status: TestStatus;
  error: string;
  hasValidTest: boolean;
  toolChanges: { added: string[]; removed: string[] } | null;
}

interface EditServerResponse {
  server: McpServer;
}

interface OAuthTestStatusResponse {
  status?: string;
  hasTokens?: boolean;
  error?: string;
  clientCredentials?: { clientId?: string; clientSecret?: string };
}

const STEPS = [
  {
    id: "details",
    title: "Server Details",
    description: "Basic information about your MCP Server",
    icon: ServerIcon,
  },
  {
    id: "auth",
    title: "Authentication",
    description: "Configure how to authenticate with your server",
    icon: Shield,
  },
  {
    id: "test",
    title: "Test & Configure",
    description: "Test connection and select available tools",
    icon: Terminal,
  },
  {
    id: "explanation",
    title: "Submission",
    description: "Explain your use case for approval",
    icon: FileText,
  },
] as const;

const DEFAULT_SCOPES = ["offline_access", ""];
const LOGO_TYPES = [
  "image/png",
  "image/jpeg",
  "image/jpg",
  "image/gif",
  "image/webp",
  "image/svg+xml",
];

function isHttpUrl(value: string): boolean {
  if (!value) return false;
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

function isGitHubAuthorizationServer(value: string): boolean {
  try {
    const host = new URL(value).hostname.toLowerCase();
    return host === "github.com" || host.endsWith(".github.com");
  } catch {
    return false;
  }
}

function getString(config: Record<string, unknown> | undefined, key: string): string {
  const value = config?.[key];
  return typeof value === "string" ? value : "";
}

export default function ServersRegisterPage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const editId = searchParams.get("edit") ?? searchParams.get("id") ?? "";
  const isEditMode = Boolean(editId);

  const [loadingServer, setLoadingServer] = useState(isEditMode);
  const [submitting, setSubmitting] = useState(false);
  const [step, setStep] = useState(0);

  const [name, setName] = useState("");
  const [remoteUrl, setRemoteUrl] = useState("");
  const [description, setDescription] = useState("");
  const [representativeQueries, setRepresentativeQueries] = useState("");
  const [logoFile, setLogoFile] = useState<File | null>(null);
  const [logoPreview, setLogoPreview] = useState("");
  const [existingLogoUrl, setExistingLogoUrl] = useState("");
  const [originalName, setOriginalName] = useState("");

  const [explanation, setExplanation] = useState("");
  const [authType, setAuthType] = useState<AuthType>("none");
  const [authorizationUrl, setAuthorizationUrl] = useState("");
  const [tokenUrl, setTokenUrl] = useState("");
  const [revokeUrl, setRevokeUrl] = useState("");
  const [registrationUrl, setRegistrationUrl] = useState("");
  const [clientId, setClientId] = useState("");
  const [clientSecret, setClientSecret] = useState("");
  const [showSecret, setShowSecret] = useState(false);
  const [configName, setConfigName] = useState("OAUTH_TOKEN");
  const [updateClientSecret, setUpdateClientSecret] = useState(false);
  const [scopes, setScopes] = useState<string[]>(DEFAULT_SCOPES);
  const [scopesEditable, setScopesEditable] = useState(false);
  const [discoveryLoading, setDiscoveryLoading] = useState(false);
  const [discoveryError, setDiscoveryError] = useState("");
  const [pkceMethod, setPkceMethod] = useState("S256");
  const [pkceMethods, setPkceMethods] = useState<string[]>(["S256", "plain"]);
  const [apiKeyName, setApiKeyName] = useState("X-API-Key");

  const [testApiKey, setTestApiKey] = useState("");
  const [testing, setTesting] = useState(false);
  const [authenticating, setAuthenticating] = useState(false);
  const [testTools, setTestTools] = useState<ToolSelectorTool[]>([]);
  const [testState, setTestState] = useState<TestState>({
    status: "idle",
    error: "",
    hasValidTest: false,
    toolChanges: null,
  });
  const [oauthAuthenticated, setOauthAuthenticated] = useState(false);

  const [formErrors, setFormErrors] = useState<Record<string, string>>({});
  const [nameStatus, setNameStatus] = useState<NameStatus>("idle");
  const [nameStatusMessage, setNameStatusMessage] = useState("");
  const [activeReviewOpen, setActiveReviewOpen] = useState(false);
  const [generalError, setGeneralError] = useState("");

  const loadedEditRef = useRef(false);

  useEffect(() => {
    if (!isEditMode || loadedEditRef.current) return;
    loadedEditRef.current = true;
    setLoadingServer(true);
    void api
      .get<EditServerResponse>(`/api/mcp/servers/${editId}`)
      .then(({ server }) => {
        setName(server.name);
        setOriginalName(server.name);
        setRemoteUrl(server.endpoint ?? "");
        setDescription(server.description ?? "");
        setRepresentativeQueries((server.representative_queries ?? []).join("\n"));
        setExistingLogoUrl(server.logo_url ?? "");
        setAuthType((server.auth_type as AuthType) ?? "none");
        const config = server.auth_config ?? {};
        setAuthorizationUrl(getString(config, "authorizationEndpoint"));
        setTokenUrl(getString(config, "tokenEndpoint"));
        setRevokeUrl(getString(config, "revokeEndpoint"));
        setRegistrationUrl(getString(config, "registrationEndpoint"));
        setClientId(getString(config, "clientId"));
        setConfigName(getString(config, "configName") || "OAUTH_TOKEN");
        const scope = getString(config, "scope");
        setScopes(scope ? [...scope.split(" ").filter(Boolean), ""] : DEFAULT_SCOPES);
        setPkceMethod(config.usePKCE === false ? "none" : "S256");
        setApiKeyName(Object.keys(server.headers ?? {})[0] ?? "X-API-Key");
        const tools = (server.allowed_tools ?? []).map((tool) => ({
          ...tool,
          enabled: tool.enabled !== false,
        }));
        setTestTools(tools);
        setTestState({
          status: "idle",
          error: "",
          hasValidTest: true,
          toolChanges: null,
        });
      })
      .catch(() => {
        setFormErrors({ general: "Failed to load server data for editing" });
      })
      .finally(() => setLoadingServer(false));
  }, [editId, isEditMode]);

  useEffect(() => {
    const trimmed = name.trim();
    if (!trimmed) {
      setNameStatus("idle");
      setNameStatusMessage("");
      return;
    }
    if (isEditMode && trimmed === originalName) {
      setNameStatus("valid");
      setNameStatusMessage("Server name is available");
      return;
    }
    setNameStatus("checking");
    setNameStatusMessage("");
    let cancelled = false;
    const timer = window.setTimeout(() => {
      void api
        .get<{ exists: boolean; serverId?: string }>("/api/mcp/servers/check-name", {
          name: trimmed,
        })
        .then((result) => {
          if (cancelled) return;
          if (result.exists && result.serverId !== editId) {
            setNameStatus("invalid");
            setNameStatusMessage(`Server name "${trimmed}" is already taken`);
          } else {
            setNameStatus("valid");
            setNameStatusMessage("Server name is available");
          }
        })
        .catch(() => {
          if (!cancelled) {
            setNameStatus("idle");
            setNameStatusMessage("");
          }
        });
    }, 500);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [editId, isEditMode, name, originalName]);

  const stepOneValid = Boolean(name && remoteUrl && nameStatus === "valid") && isHttpUrl(remoteUrl);
  const stepTwoValid =
    authType === "none"
      ? true
      : authType === "oauth"
        ? Boolean(authorizationUrl && tokenUrl && (clientId || registrationUrl))
        : Boolean(apiKeyName);
  const stepThreeValid = testState.hasValidTest;
  const stepFourValid = explanation.trim().length > 0;
  const isGitHubOAuth = isGitHubAuthorizationServer(authorizationUrl);

  const canGoNext =
    step === 0 ? stepOneValid : step === 1 ? stepTwoValid : step === 2 ? stepThreeValid : false;
  const canSubmit = step === 3 && stepFourValid && !submitting;

  function buildAuthConfig() {
    // Key names match the API contract consumed by
    // GET /api/oauth/test/authorize (and the original bundle's HP helper):
    // registrationUrl is deliberately not registrationEndpoint.
    return {
      authorizationEndpoint: authorizationUrl,
      tokenEndpoint: tokenUrl,
      ...(revokeUrl ? { revokeEndpoint: revokeUrl } : {}),
      ...(registrationUrl.trim() ? { registrationUrl: registrationUrl } : {}),
      ...(clientId.trim() ? { clientId } : {}),
      ...(clientSecret.trim() ? { clientSecret } : {}),
      scope: scopes.filter(Boolean).join(" "),
      redirectUri: `${window.location.origin}/api/oauth/callback`,
      endpoint: remoteUrl,
      usePKCE: pkceMethod !== "none",
      ...(isEditMode && editId ? { serverId: editId, isEditMode: true } : {}),
      configName,
    };
  }

  function handleLogoChange(file: File | null) {
    if (!file) {
      setLogoFile(null);
      setLogoPreview("");
      return;
    }
    if (!LOGO_TYPES.includes(file.type)) {
      setFormErrors((prev) => ({
        ...prev,
        logo: "Please select a valid image file (PNG, JPEG, GIF, WebP, or SVG)",
      }));
      return;
    }
    if (file.size > 2 * 1024 * 1024) {
      setFormErrors((prev) => ({ ...prev, logo: "Image file must be less than 2MB" }));
      return;
    }
    setFormErrors((prev) => {
      const next = { ...prev };
      delete next.logo;
      return next;
    });
    setLogoFile(file);
    if (typeof URL.createObjectURL === "function") {
      setLogoPreview(URL.createObjectURL(file));
    }
  }

  async function handleDiscovery() {
    if (!remoteUrl || !isHttpUrl(remoteUrl)) return;
    setDiscoveryLoading(true);
    setDiscoveryError("");
    try {
      const result = await discoverOAuthSettings(remoteUrl);
      setAuthorizationUrl(result.authorizationEndpoint);
      setTokenUrl(result.tokenEndpoint);
      setRevokeUrl(result.revokeEndpoint);
      setRegistrationUrl(result.registrationEndpoint);
      setPkceMethods(result.supportedPkceMethods);
      setPkceMethod(
        result.supportedPkceMethods.includes("S256")
          ? "S256"
          : (result.supportedPkceMethods[0] ?? "none"),
      );
      setScopes(result.discoveredScopes);
    } catch (err) {
      setDiscoveryError(`Discovery failed: ${parseError(err)}`);
    } finally {
      setDiscoveryLoading(false);
    }
  }

  function resetTestState() {
    setTestState({ status: "idle", error: "", hasValidTest: false, toolChanges: null });
  }

  async function handleSignInWithOAuth() {
    if (!authorizationUrl || (!clientId && !registrationUrl)) return;
    setAuthenticating(true);
    const serverConfig = buildAuthConfig();
    const popup = window.open(
      `/api/oauth/test/authorize?server_config=${encodeURIComponent(JSON.stringify(serverConfig))}&popup=true`,
      "oauth-popup",
      "width=500,height=700,left=400,top=100",
    );
    if (!popup) {
      setAuthenticating(false);
      setTestState({
        status: "error",
        error: "Popup blocked. Please allow popups for this site and try again.",
        hasValidTest: false,
        toolChanges: null,
      });
      return;
    }
    let attempts = 0;
    let closedPolls = 0;
    await new Promise<void>((resolve, reject) => {
      const interval = window.setInterval(() => {
        attempts += 1;
        void api
          .get<OAuthTestStatusResponse>("/api/oauth/test/status")
          .then((status) => {
            if (status.status === "success" && status.hasTokens) {
              window.clearInterval(interval);
              popup.close();
              setOauthAuthenticated(true);
              if (status.clientCredentials?.clientId)
                setClientId(status.clientCredentials.clientId);
              if (status.clientCredentials?.clientSecret) {
                setClientSecret(status.clientCredentials.clientSecret);
              }
              resetTestState();
              setStep(2);
              resolve();
            } else if (status.status === "error") {
              if (popup.closed) {
                window.clearInterval(interval);
                reject(new Error(status.error || "OAuth authentication failed"));
              }
            }
            if (popup.closed) closedPolls += 1;
            if (closedPolls > 5) {
              window.clearInterval(interval);
              reject(new Error("OAuth authentication was cancelled or failed"));
            }
            if (attempts > 300) {
              window.clearInterval(interval);
              reject(new Error("OAuth authentication timed out"));
            }
          })
          .catch((err: unknown) => {
            window.clearInterval(interval);
            reject(err instanceof Error ? err : new Error("OAuth authentication failed"));
          });
      }, 1000);
    })
      .catch((err: unknown) => {
        setTestState({
          status: "error",
          error: parseError(err),
          hasValidTest: false,
          toolChanges: null,
        });
      })
      .finally(() => {
        setAuthenticating(false);
      });
  }

  async function handleTestConnection() {
    setGeneralError("");
    if (!remoteUrl || !isHttpUrl(remoteUrl)) {
      setTestState({
        status: "error",
        error: "Please provide a valid Remote URL",
        hasValidTest: false,
        toolChanges: null,
      });
      return;
    }
    if (authType === "oauth" && !oauthAuthenticated) {
      setTestState({
        status: "error",
        error: "Please sign in with OAuth first",
        hasValidTest: false,
        toolChanges: null,
      });
      return;
    }
    if (authType === "apikey" && !apiKeyName) {
      setTestState({
        status: "error",
        error: "API Key configuration is incomplete for testing",
        hasValidTest: false,
        toolChanges: null,
      });
      return;
    }
    setTesting(true);
    try {
      const data = await api.post<{ success?: boolean; tools?: ToolMetadata[] }>(
        "/api/mcp/servers/test-connection",
        {
          endpoint: remoteUrl,
          auth_type: authType,
          auth_config: buildAuthConfig(),
          ...(authType === "apikey"
            ? { test_api_key: testApiKey, api_key_header: apiKeyName }
            : {}),
        },
      );
      const previous = testTools;
      const previousByName = new Map(previous.map((tool) => [tool.name, tool]));
      const incoming = data.tools ?? [];
      const merged: ToolSelectorTool[] = incoming.map((tool) => ({
        ...tool,
        enabled: previousByName.get(tool.name)?.enabled ?? true,
        isNew: !previousByName.has(tool.name),
      }));
      merged.sort((a, b) => Number(Boolean(b.isNew)) - Number(Boolean(a.isNew)));
      const added = merged.filter((tool) => tool.isNew).map((tool) => tool.name);
      const removed = previous
        .filter((tool) => !incoming.some((next) => next.name === tool.name))
        .map((tool) => tool.name);
      setTestTools(merged);
      setTestState({
        status: "success",
        error: "",
        hasValidTest: true,
        toolChanges: { added, removed },
      });
    } catch (err) {
      setTestState({
        status: "error",
        error: parseError(err) || "Connection test failed",
        hasValidTest: false,
        toolChanges: null,
      });
    } finally {
      setTesting(false);
    }
  }

  function validateSubmit(): Record<string, string> {
    const errors: Record<string, string> = {};
    const trimmedName = name.trim();
    if (!trimmedName) errors.name = "Server name is required";
    else if (nameStatus === "invalid") errors.name = nameStatusMessage;
    else if (nameStatus !== "valid") errors.name = "Please wait for name validation to complete";

    if (!remoteUrl.trim()) errors.remoteUrl = "Remote URL is required";
    else if (!isHttpUrl(remoteUrl)) errors.remoteUrl = "Must be a valid http or https URL";

    if (authType === "oauth") {
      if (!authorizationUrl) errors.authorizationUrl = "Authorization URL is required for OAuth";
      else if (!isHttpUrl(authorizationUrl))
        errors.authorizationUrl = "Must be a valid http or https URL";
      if (!tokenUrl) errors.tokenUrl = "Token URL is required for OAuth";
      else if (!isHttpUrl(tokenUrl)) errors.tokenUrl = "Must be a valid http or https URL";
      if (revokeUrl && !isHttpUrl(revokeUrl))
        errors.revokeUrl = "Must be a valid http or https URL";
      if (registrationUrl && !isHttpUrl(registrationUrl))
        errors.registrationUrl = "Must be a valid http or https URL";
      if (!configName.trim()) errors.configName = "Config name is required for OAuth";
      if (!clientId && !registrationUrl)
        errors.clientId = "Client ID is required when no registration URL is provided";
      if (scopes.filter((scope) => scope.trim()).length === 0)
        errors.scopes = "At least one scope is required for OAuth";
    }
    if (authType === "apikey" && !apiKeyName.trim()) errors.apiKeyName = "Header name is required";

    if (!testState.hasValidTest) errors.test = "Please test the connection before submitting";
    if (testState.hasValidTest && testTools.length === 0 && authType !== "none") {
      errors.test = "Connection test is required to retrieve server tools";
    }
    return errors;
  }

  async function handleSubmit() {
    const errors = validateSubmit();
    setFormErrors(errors);
    if (Object.keys(errors).length > 0) return;
    setSubmitting(true);
    setGeneralError("");
    try {
      const formData = new FormData();
      formData.append("name", name.trim());
      formData.append("description", description);
      formData.append(
        "representative_queries",
        JSON.stringify(
          representativeQueries
            .split("\n")
            .map((line) => line.trim())
            .filter(Boolean),
        ),
      );
      formData.append("endpoint", remoteUrl.trim());
      formData.append("transport", "http");
      formData.append("auth_type", authType);
      formData.append("auth_config", JSON.stringify(buildAuthConfig()));
      formData.append(
        "headers",
        JSON.stringify(
          authType === "apikey" && apiKeyName ? { [apiKeyName]: "<PLACEHOLDER>" } : {},
        ),
      );
      formData.append(
        "allowed_tools",
        JSON.stringify(
          testTools.map((tool) => ({
            name: tool.name,
            description: tool.description,
            inputSchema: tool.inputSchema,
            enabled: tool.enabled !== false,
          })),
        ),
      );
      formData.append("submission_note", explanation.trim());
      formData.append("status", "pending");
      if (logoFile) formData.append("logo", logoFile);

      if (isEditMode) {
        await api.request(`/api/mcp/servers/${editId}`, { method: "PUT", body: formData });
      } else {
        await api.postForm("/api/mcp/servers", formData);
      }
      navigate("/admin/server-registry/pending");
    } catch (err) {
      const message = parseError(err) || "Failed to register server";
      if (message.includes("Cannot update server while it has an active review")) {
        setActiveReviewOpen(true);
      } else {
        setGeneralError(message);
      }
    } finally {
      setSubmitting(false);
    }
  }

  const errorMessages = Object.values(formErrors).filter(Boolean);
  const allErrors = [...errorMessages, ...(generalError ? [generalError] : [])];

  if (loadingServer) {
    return (
      <PageContainer>
        <div className="flex flex-col items-center justify-center gap-3 py-16">
          <div className="border-muted-foreground/40 border-t-foreground size-8 animate-spin rounded-full border-2" />
          <p className="text-muted-foreground text-sm">Loading server data...</p>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        title={isEditMode ? "Edit MCP Server" : "Register MCP Server"}
        description={
          isEditMode
            ? "Update the MCP server configuration."
            : "Register a new MCP Server for approval in the server registry."
        }
      />

      <div className="flex items-start gap-2">
        {STEPS.map((item, index) => {
          const Icon = item.icon;
          return (
            <Fragment key={item.id}>
              <div className="flex min-w-0 flex-1 items-start justify-center gap-2 sm:justify-start">
                <div
                  className={`flex size-9 shrink-0 items-center justify-center rounded-full border ${
                    index < step
                      ? "border-primary bg-primary text-primary-foreground"
                      : index === step
                        ? "border-primary text-primary"
                        : "text-muted-foreground border-muted-foreground/30"
                  }`}
                >
                  {index < step ? <Check className="size-4" /> : <Icon className="size-4" />}
                </div>
                <div className="hidden min-w-0 sm:block">
                  <p className="text-sm leading-tight font-medium">{item.title}</p>
                  <p className="text-muted-foreground mt-0.5 hidden text-xs leading-snug lg:block">
                    {item.description}
                  </p>
                </div>
              </div>
              {index < STEPS.length - 1 ? (
                <div
                  className={`mt-[18px] hidden h-px w-6 shrink-0 lg:block ${
                    index < step ? "bg-primary" : "bg-border"
                  }`}
                />
              ) : null}
            </Fragment>
          );
        })}
      </div>

      {allErrors.length > 0 ? (
        <div
          role="alert"
          className="bg-destructive/15 border-destructive/20 text-destructive rounded-md border p-4 text-sm"
        >
          <p className="flex items-center gap-2 font-medium">
            <TriangleAlert className="size-4" />
            Please fix the following errors:
          </p>
          <ul className="mt-2 list-disc space-y-1 pl-5">
            {allErrors.map((message, index) => (
              <li key={`${message}-${index}`}>{message}</li>
            ))}
          </ul>
        </div>
      ) : null}

      {step === 0 ? (
        <Card>
          <CardHeader>
            <CardTitle>Server Details</CardTitle>
            <CardDescription>
              Basic information about the MCP Server you want to register.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-5">
            <div className="space-y-2">
              <Label htmlFor="name">Server Name</Label>
              <div className="relative">
                <Input
                  id="name"
                  value={name}
                  placeholder="e.g., Weather API Server"
                  aria-invalid={Boolean(formErrors.name) || nameStatus === "invalid"}
                  className={
                    formErrors.name || nameStatus === "invalid"
                      ? "border-destructive pr-9"
                      : nameStatus === "valid"
                        ? "border-green-500 pr-9"
                        : "pr-9"
                  }
                  onChange={(event) => {
                    setName(event.target.value);
                    setNameStatus("checking");
                    setFormErrors((prev) => {
                      const next = { ...prev };
                      delete next.name;
                      return next;
                    });
                  }}
                />
                <span className="absolute top-1/2 right-3 -translate-y-1/2">
                  {nameStatus === "checking" ? (
                    <Loader2 className="text-muted-foreground size-4 animate-spin" />
                  ) : nameStatus === "valid" ? (
                    <CheckCircle2 className="size-4 text-green-600" />
                  ) : nameStatus === "invalid" ? (
                    <XCircle className="text-destructive size-4" />
                  ) : null}
                </span>
              </div>
              {nameStatus === "valid" ? (
                <p className="text-sm text-green-600">{nameStatusMessage}</p>
              ) : null}
              {nameStatus === "invalid" ? (
                <p className="text-destructive text-sm">{nameStatusMessage}</p>
              ) : null}
              {formErrors.name ? (
                <p className="text-destructive text-sm">{formErrors.name}</p>
              ) : null}
            </div>

            <div className="space-y-2">
              <Label htmlFor="remoteUrl">Remote URL</Label>
              <Input
                id="remoteUrl"
                type="url"
                value={remoteUrl}
                placeholder="https://api.example.com/mcp"
                aria-invalid={Boolean(formErrors.remoteUrl)}
                className={formErrors.remoteUrl ? "border-destructive" : undefined}
                onChange={(event) => {
                  setRemoteUrl(event.target.value);
                  resetTestState();
                  setFormErrors((prev) => {
                    const next = { ...prev };
                    delete next.remoteUrl;
                    return next;
                  });
                }}
              />
              {formErrors.remoteUrl ? (
                <p className="text-destructive text-sm">{formErrors.remoteUrl}</p>
              ) : null}
              <p className="text-muted-foreground text-sm">
                Must be a valid HTTP or HTTPS URL where the MCP Server is deployed.
              </p>
            </div>

            <div className="space-y-2">
              <Label htmlFor="description">Description</Label>
              <Textarea
                id="description"
                rows={3}
                value={description}
                placeholder="Describe what this MCP Server does and its capabilities..."
                onChange={(event) => setDescription(event.target.value)}
              />
              <p className="text-muted-foreground text-sm">
                This description will be displayed in the server listing and help users understand
                what your server provides.
              </p>
            </div>

            <div className="space-y-2">
              <Label htmlFor="representativeQueries">Representative queries (Optional)</Label>
              <Textarea
                id="representativeQueries"
                rows={3}
                value={representativeQueries}
                placeholder={"What is the error rate of service X?\nAcknowledge incident 1234"}
                onChange={(event) => setRepresentativeQueries(event.target.value)}
              />
              <p className="text-muted-foreground text-sm">
                One example question per line. These help agents find your server when searching for
                what it can do.
              </p>
            </div>

            <div className="space-y-2">
              <Label htmlFor="icon">Server Icon (Optional)</Label>
              {logoFile ? (
                <div className="flex items-center justify-between gap-3 rounded-md border p-3">
                  <div className="flex items-center gap-3">
                    {logoPreview ? (
                      <img src={logoPreview} alt="" className="h-10 w-10 rounded object-cover" />
                    ) : null}
                    <div>
                      <p className="text-sm font-medium">{logoFile.name}</p>
                      <p className="text-muted-foreground text-xs">
                        ({(logoFile.size / 1024).toFixed(1)} KB)
                      </p>
                    </div>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      setLogoFile(null);
                      setLogoPreview("");
                    }}
                  >
                    Remove
                  </Button>
                </div>
              ) : existingLogoUrl ? (
                <div className="flex items-center justify-between gap-3 rounded-md border p-3">
                  <div className="flex items-center gap-3">
                    <img
                      src={existingLogoUrl}
                      alt="Current logo"
                      className="h-10 w-10 rounded object-cover"
                    />
                    <div>
                      <p className="text-sm font-medium">Current logo</p>
                      <p className="text-muted-foreground text-xs">
                        {isEditMode ? "Edit to upload new logo" : "Logo uploaded"}
                      </p>
                    </div>
                  </div>
                  <Button variant="outline" size="sm" onClick={() => setExistingLogoUrl("")}>
                    Remove Logo
                  </Button>
                </div>
              ) : (
                <label
                  htmlFor="icon"
                  className="hover:bg-muted/50 flex h-24 w-24 cursor-pointer flex-col items-center justify-center gap-1 rounded-md border border-dashed text-center text-xs"
                >
                  <Upload className="text-muted-foreground size-5" />
                  <span className="text-muted-foreground">Upload</span>
                </label>
              )}
              <input
                id="icon"
                type="file"
                accept="image/png,image/jpeg,image/jpg,image/gif,image/webp,image/svg+xml,.svg"
                className="sr-only"
                onChange={(event) => handleLogoChange(event.target.files?.[0] ?? null)}
              />
              {formErrors.logo ? (
                <p className="text-destructive text-sm">{formErrors.logo}</p>
              ) : null}
              <p className="text-muted-foreground text-xs">
                Upload a square image (PNG, JPEG, GIF, WebP, or SVG)
              </p>
              <p className="text-muted-foreground text-xs">Maximum file size: 2MB</p>
              <p className="text-muted-foreground text-xs">Recommended size: 256x256 pixels</p>
            </div>
          </CardContent>
        </Card>
      ) : null}

      {step === 1 ? (
        <Card>
          <CardHeader>
            <CardTitle>Authentication</CardTitle>
            <CardDescription>Configure how to authenticate with this MCP Server.</CardDescription>
          </CardHeader>
          <CardContent>
            <Tabs value={authType} onValueChange={(value) => setAuthType(value as AuthType)}>
              <TabsList className="grid w-full grid-cols-3">
                <TabsTrigger value="none">None</TabsTrigger>
                <TabsTrigger value="oauth">OAuth</TabsTrigger>
                <TabsTrigger value="apikey">API Key</TabsTrigger>
              </TabsList>

              <TabsContent value="none" className="pt-4">
                <p className="text-muted-foreground text-sm">
                  No authentication required for this server.
                </p>
              </TabsContent>

              <TabsContent value="oauth" className="space-y-5 pt-4">
                <div className="space-y-2">
                  <Label htmlFor="discoveryUrl">OAuth Server Discovery</Label>
                  <Input
                    id="discoveryUrl"
                    type="url"
                    value={remoteUrl}
                    placeholder="https://auth.example.com"
                    onChange={(event) => setRemoteUrl(event.target.value)}
                  />
                  <Button
                    variant="outline"
                    disabled={!remoteUrl || !isHttpUrl(remoteUrl) || discoveryLoading}
                    onClick={() => void handleDiscovery()}
                  >
                    {discoveryLoading ? <Loader2 className="animate-spin" /> : null}
                    {discoveryLoading ? "Discovering..." : "Auto-discover OAuth Settings"}
                  </Button>
                  <p className="text-muted-foreground text-sm">
                    Click to automatically discover OAuth endpoints from the server&apos;s
                    well-known configuration.
                  </p>
                  {discoveryError ? <p className="text-sm text-red-600">{discoveryError}</p> : null}
                </div>

                <div className="grid gap-4 md:grid-cols-2">
                  <div className="space-y-2">
                    <Label htmlFor="authorizationUrl">Authorization URL *</Label>
                    <Input
                      id="authorizationUrl"
                      type="url"
                      value={authorizationUrl}
                      placeholder="https://auth.example.com/oauth/authorize"
                      onChange={(event) => setAuthorizationUrl(event.target.value)}
                    />
                  </div>
                  <div className="space-y-2">
                    <Label htmlFor="tokenUrl">Token URL *</Label>
                    <Input
                      id="tokenUrl"
                      type="url"
                      value={tokenUrl}
                      placeholder="https://auth.example.com/oauth/token"
                      onChange={(event) => setTokenUrl(event.target.value)}
                    />
                  </div>
                  <div className="space-y-2">
                    <Label htmlFor="revokeUrl">Revoke URL (Optional)</Label>
                    <Input
                      id="revokeUrl"
                      type="url"
                      value={revokeUrl}
                      placeholder="https://auth.example.com/oauth/revoke"
                      onChange={(event) => setRevokeUrl(event.target.value)}
                    />
                  </div>
                  <div className="space-y-2">
                    <Label htmlFor="registrationUrl">Registration URL (Optional)</Label>
                    <Input
                      id="registrationUrl"
                      type="url"
                      value={registrationUrl}
                      placeholder="https://auth.example.com/oauth/register"
                      onChange={(event) => setRegistrationUrl(event.target.value)}
                    />
                    <p className="text-muted-foreground text-sm">
                      If provided, client credentials can be dynamically registered
                    </p>
                  </div>
                </div>

                <div className="space-y-2">
                  <Label htmlFor="pkceMethod">PKCE Code Challenge Method</Label>
                  <Select
                    id="pkceMethod"
                    value={pkceMethod}
                    onChange={(event) => setPkceMethod(event.target.value)}
                  >
                    <option value="none">None (No PKCE)</option>
                    {pkceMethods
                      .filter((method) => method !== "none")
                      .map((method) => (
                        <option key={method} value={method}>
                          {method}
                        </option>
                      ))}
                  </Select>
                </div>

                <div className="space-y-4 border-t pt-4">
                  <p className="font-medium">Client Configuration</p>
                  {registrationUrl ? (
                    <div className="flex items-start gap-2 rounded-md border border-green-200 bg-green-50 p-3 text-sm text-green-800">
                      <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-green-600" />
                      <div>
                        <p className="font-medium">Dynamic Client Registration supported</p>
                        <p className="mt-1">
                          This server supports automatic client registration. If you don&apos;t
                          provide client credentials, they will be registered automatically during
                          the OAuth flow.
                        </p>
                      </div>
                    </div>
                  ) : authorizationUrl && tokenUrl && !clientId.trim() ? (
                    <div className="flex items-start gap-2 rounded-md border border-amber-200 bg-amber-50 p-3 text-sm text-amber-800">
                      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-amber-600" />
                      <div>
                        <p className="font-medium">
                          {isGitHubOAuth
                            ? "GitHub does not support Dynamic Client Registration"
                            : "Manual client registration required"}
                        </p>
                        <p className="mt-1">
                          {isGitHubOAuth
                            ? "GitHub publishes OAuth endpoints but no registration endpoint, so the console cannot create a client automatically."
                            : "This provider does not advertise a dynamic client registration endpoint, so the console cannot create an OAuth client for you."}
                        </p>
                        <ol className="mt-2 list-decimal space-y-1 pl-4">
                          <li>
                            {isGitHubOAuth
                              ? "Create an OAuth App under Settings → Developer settings → OAuth Apps."
                              : "Create an OAuth application in the provider's developer settings."}
                          </li>
                          <li>Set its callback/redirect URL to the value shown below.</li>
                          <li>Paste the generated Client ID and secret into the fields below.</li>
                        </ol>
                        {isGitHubOAuth ? (
                          <p className="mt-2 text-xs">
                            Alternatively, use a GitHub personal access token with the API Key tab.
                          </p>
                        ) : null}
                      </div>
                    </div>
                  ) : null}

                  <div className="space-y-2">
                    <Label htmlFor="clientId">
                      {registrationUrl ? "Client ID (Optional)" : "Client ID *"}
                    </Label>
                    <Input
                      id="clientId"
                      value={clientId}
                      placeholder="my-oauth-client-id"
                      onChange={(event) => setClientId(event.target.value)}
                    />
                  </div>

                  <div className="space-y-2">
                    <Label htmlFor="clientSecret">Client Secret (Optional)</Label>
                    {isEditMode ? (
                      <label className="flex items-center gap-2 text-sm">
                        <Switch
                          checked={updateClientSecret}
                          onCheckedChange={setUpdateClientSecret}
                        />
                        Update client secret (leave unchecked to keep existing)
                      </label>
                    ) : null}
                    <div className="relative">
                      <Input
                        id="clientSecret"
                        type={showSecret ? "text" : "password"}
                        value={clientSecret}
                        placeholder={
                          isEditMode && !updateClientSecret
                            ? "Leave blank to keep existing"
                            : updateClientSecret || !isEditMode
                              ? "Enter new client secret..."
                              : "client-secret-value"
                        }
                        disabled={isEditMode && !updateClientSecret}
                        className="pr-9"
                        onChange={(event) => setClientSecret(event.target.value)}
                      />
                      <button
                        type="button"
                        aria-label={showSecret ? "Hide client secret" : "Show client secret"}
                        className="text-muted-foreground absolute top-1/2 right-3 -translate-y-1/2"
                        onClick={() => setShowSecret((value) => !value)}
                      >
                        {showSecret ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                      </button>
                    </div>
                  </div>

                  <div className="space-y-2">
                    <Label htmlFor="configName">Config Name *</Label>
                    <Input
                      id="configName"
                      value={configName}
                      onChange={(event) => setConfigName(event.target.value)}
                    />
                    <p className="text-muted-foreground text-sm">
                      Name used to reference the OAuth token in your MCP server code (e.g.,
                      process.env.OAUTH_TOKEN)
                    </p>
                  </div>

                  <div className="space-y-2">
                    <Label>OAuth Scopes</Label>
                    {formErrors.scopes ? (
                      <p className="text-destructive text-sm">{formErrors.scopes}</p>
                    ) : null}
                    <div className="space-y-2">
                      {scopes.map((scope, index) => (
                        <div key={index} className="flex items-center gap-2">
                          <Input
                            value={scope}
                            placeholder="scope-name (e.g., read, write, profile)"
                            onChange={(event) =>
                              setScopes((prev) =>
                                prev.map((item, itemIndex) =>
                                  itemIndex === index ? event.target.value : item,
                                ),
                              )
                            }
                          />
                          <Button
                            variant="ghost"
                            size="icon"
                            aria-label="Remove scope"
                            disabled={scopes.length === 1}
                            onClick={() =>
                              setScopes((prev) =>
                                prev.filter((_, itemIndex) => itemIndex !== index),
                              )
                            }
                          >
                            <Trash2 />
                          </Button>
                        </div>
                      ))}
                    </div>
                    <Button
                      variant="outline"
                      className="w-full"
                      onClick={() => setScopes((prev) => [...prev, ""])}
                    >
                      <Plus />
                      Add Scope
                    </Button>
                    <label className="flex items-center gap-2 text-sm">
                      <Switch checked={scopesEditable} onCheckedChange={setScopesEditable} />
                      Allow users to edit scopes during installation
                    </label>
                    {!scopesEditable ? (
                      <p className="text-muted-foreground text-sm">
                        💡 It&apos;s recommended to keep scopes editable disabled and let the OAuth
                        provider handle scope selection.
                      </p>
                    ) : null}
                  </div>

                  <div className="rounded-md border border-blue-200 bg-blue-50 p-3 text-sm">
                    <p className="font-medium text-blue-800">OAuth Callback URL</p>
                    <p className="mt-1 text-blue-700">
                      Configure your OAuth client with this callback URL:
                    </p>
                    <div className="mt-2 flex flex-wrap items-center gap-2">
                      <code className="bg-background flex-1 rounded px-2 py-1 text-xs">
                        {window.location.origin}/api/oauth/callback
                      </code>
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => {
                          void copyToClipboard(
                            `${window.location.origin}/api/oauth/callback`,
                          ).catch(() => undefined);
                        }}
                      >
                        <Copy />
                        Copy
                      </Button>
                    </div>
                  </div>
                </div>
              </TabsContent>

              <TabsContent value="apikey" className="space-y-4 pt-4">
                <div className="space-y-2">
                  <Label htmlFor="apiKeyName">Header Name *</Label>
                  <Input
                    id="apiKeyName"
                    value={apiKeyName}
                    placeholder="X-API-Key"
                    onChange={(event) => setApiKeyName(event.target.value)}
                  />
                  <p className="text-muted-foreground text-sm">
                    The HTTP header name where the API key should be sent (e.g., X-API-Key,
                    Authorization)
                  </p>
                </div>
                <div className="rounded-md border border-blue-200 bg-blue-50 p-3 text-sm text-blue-800">
                  <p>
                    💡 <strong>Note:</strong> API key values are not stored in the registration.
                    Users will provide their own API keys when configuring this server.
                  </p>
                </div>
              </TabsContent>
            </Tabs>
          </CardContent>
        </Card>
      ) : null}

      {step === 2 ? (
        <Card>
          <CardHeader>
            <CardTitle>Test Connection &amp; Configure Tools</CardTitle>
            <CardDescription>
              {authType === "none"
                ? "Test your server connection and select which tools to make available."
                : "Test your authentication setup and select which tools to make available."}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-5">
            {authType === "oauth" ? (
              <div className="space-y-4">
                <div className="rounded-md border p-4">
                  <p className="font-medium">OAuth Authentication</p>
                  <p className="text-muted-foreground text-sm">
                    Sign in to get an access token for testing
                  </p>
                  {oauthAuthenticated ? (
                    <p className="mt-2 flex items-center gap-2 text-sm text-green-600">
                      <CheckCircle2 className="size-4" />
                      OAuth Authentication Successful
                    </p>
                  ) : (
                    <Button
                      variant="outline"
                      className="mt-2"
                      disabled={
                        authenticating || !authorizationUrl || (!clientId && !registrationUrl)
                      }
                      onClick={() => void handleSignInWithOAuth()}
                    >
                      {authenticating ? <Loader2 className="animate-spin" /> : null}
                      {authenticating ? "Authenticating..." : "Sign In with OAuth"}
                    </Button>
                  )}
                </div>
                {oauthAuthenticated ? (
                  <div className="rounded-md border p-4">
                    <p className="font-medium">Connection Test</p>
                    <p className="text-muted-foreground text-sm">
                      Test your OAuth authentication and retrieve available tools.
                    </p>
                    <Button
                      className="mt-2"
                      disabled={testing || !remoteUrl || !isHttpUrl(remoteUrl)}
                      onClick={() => void handleTestConnection()}
                    >
                      {testing ? <Loader2 className="animate-spin" /> : null}
                      {testing ? "Testing..." : "Test Connection"}
                    </Button>
                  </div>
                ) : null}
              </div>
            ) : null}

            {authType === "apikey" ? (
              <div className="space-y-4">
                <div className="rounded-md border p-4">
                  <p className="font-medium">Test API Key</p>
                  <p className="text-muted-foreground text-sm">
                    Provide a test API key to verify connection (not stored)
                  </p>
                  <div className="mt-2 space-y-2">
                    <Label htmlFor="testApiKey">API Key Value</Label>
                    <Input
                      id="testApiKey"
                      type="password"
                      value={testApiKey}
                      placeholder="Enter your API key for testing..."
                      onChange={(event) => setTestApiKey(event.target.value)}
                    />
                    <p className="text-muted-foreground text-sm">
                      This key is only used for testing and will not be saved
                    </p>
                  </div>
                </div>
                {testApiKey ? (
                  <div className="rounded-md border p-4">
                    <p className="font-medium">Connection Test</p>
                    <p className="text-muted-foreground text-sm">
                      Testttttt your API key authentication and retrieve available tools.
                    </p>
                    <Button
                      className="mt-2"
                      disabled={testing || !remoteUrl}
                      onClick={() => void handleTestConnection()}
                    >
                      {testing ? <Loader2 className="animate-spin" /> : null}
                      {testing ? "Testing..." : "Test Connection"}
                    </Button>
                  </div>
                ) : null}
              </div>
            ) : null}

            {authType === "none" ? (
              <div className="rounded-md border p-4">
                <p className="font-medium">Connection Test</p>
                <p className="text-muted-foreground text-sm">
                  Test your server connection and retrieve available tools.
                </p>
                <Button
                  className="mt-2"
                  disabled={testing || !remoteUrl}
                  onClick={() => void handleTestConnection()}
                >
                  {testing ? <Loader2 className="animate-spin" /> : null}
                  {testing ? "Testing..." : "Test Connection"}
                </Button>
              </div>
            ) : null}

            {testState.status === "success" ? (
              <div className="space-y-3 rounded-md border border-green-200 bg-green-50 p-4 text-sm text-green-800">
                <p className="flex items-center gap-2 font-medium">
                  <CheckCircle2 className="size-4" />
                  Connection successful! Found {testTools.length} tool
                  {testTools.length === 1 ? "" : "s"}.
                </p>
                {testState.toolChanges && testState.toolChanges.added.length > 0 ? (
                  <div>
                    <p className="font-medium">{testState.toolChanges.added.length} new tool(s):</p>
                    <div className="mt-1 flex flex-wrap gap-1">
                      {testState.toolChanges.added.map((tool) => (
                        <code
                          key={tool}
                          className="rounded bg-white px-1.5 py-0.5 text-xs"
                          title={tool}
                        >
                          {tool.length > 30 ? `${tool.slice(0, 30)}...` : tool}
                        </code>
                      ))}
                    </div>
                  </div>
                ) : null}
                {testState.toolChanges && testState.toolChanges.removed.length > 0 ? (
                  <div>
                    <p className="font-medium">
                      {testState.toolChanges.removed.length} tool(s) removed:
                    </p>
                    <div className="mt-1 flex flex-wrap gap-1">
                      {testState.toolChanges.removed.map((tool) => (
                        <code
                          key={tool}
                          className="rounded bg-orange-100 px-1.5 py-0.5 text-xs text-orange-700 line-through"
                        >
                          {tool}
                        </code>
                      ))}
                    </div>
                  </div>
                ) : null}
              </div>
            ) : null}

            {testState.status === "error" ? (
              <div className="rounded-md border border-red-200 bg-red-50 p-4 text-sm text-red-700">
                <p className="font-medium">Connection failed</p>
                <p>{testState.error}</p>
              </div>
            ) : null}

            {testTools.length > 0 ? (
              <div className="space-y-2">
                <p className="font-medium">Available Tools</p>
                <p className="text-muted-foreground text-sm">
                  Select which tools users can access from this MCP server.
                </p>
                <ToolSelector
                  tools={testTools}
                  onToolToggle={(toolName, enabled) =>
                    setTestTools((prev) =>
                      prev.map((tool) => (tool.name === toolName ? { ...tool, enabled } : tool)),
                    )
                  }
                  onToggleAll={(enabled) =>
                    setTestTools((prev) => prev.map((tool) => ({ ...tool, enabled })))
                  }
                />
              </div>
            ) : null}
          </CardContent>
        </Card>
      ) : null}

      {step === 3 ? (
        <Card>
          <CardHeader>
            <CardTitle>Submission Explanation</CardTitle>
            <CardDescription>Help us understand your use case for this MCP Server.</CardDescription>
          </CardHeader>
          <CardContent className="space-y-2">
            <Label htmlFor="submissionExplanation">
              Describe the reason you are submitting this server for registration. How will you use
              it?
            </Label>
            <Textarea
              id="submissionExplanation"
              rows={4}
              value={explanation}
              placeholder="Explain how you plan to use this MCP Server, what problem it solves, and why it should be approved for the registry..."
              onChange={(event) => setExplanation(event.target.value)}
            />
            <p className="text-muted-foreground text-sm">
              This information helps our review team understand your intended use and speeds up the
              approval process.
            </p>
          </CardContent>
        </Card>
      ) : null}

      <div className="flex justify-between pt-2">
        <Button
          variant="outline"
          disabled={step === 0 || submitting}
          onClick={() => setStep((value) => Math.max(0, value - 1))}
        >
          Previous
        </Button>
        {step < 3 ? (
          <Button disabled={!canGoNext} onClick={() => setStep((value) => Math.min(3, value + 1))}>
            Next
          </Button>
        ) : (
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              disabled={submitting}
              onClick={() => navigate("/mcp-servers/view")}
            >
              Cancel
            </Button>
            <Button disabled={!canSubmit} onClick={() => void handleSubmit()}>
              {submitting ? <Loader2 className="animate-spin" /> : null}
              {isEditMode ? "Update Server" : "Submit for Approval"}
            </Button>
          </div>
        )}
      </div>

      <Dialog open={activeReviewOpen} onOpenChange={setActiveReviewOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Clock className="size-5 text-orange-500" />
              Active Review in Progress
            </DialogTitle>
            <DialogDescription>
              This server currently has an active review that needs to be completed before any
              updates can be made.
            </DialogDescription>
          </DialogHeader>
          <p className="text-muted-foreground text-sm">
            Please wait for the current review to be approved or rejected before attempting to
            update the server configuration.
          </p>
          <DialogFooter>
            <Button variant="outline" onClick={() => setActiveReviewOpen(false)}>
              Close
            </Button>
            <Button onClick={() => navigate("/admin/server-registry/pending")}>
              View Pending Reviews
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
