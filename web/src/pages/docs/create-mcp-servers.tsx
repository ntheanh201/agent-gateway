import { Link } from "react-router-dom";
import { ArrowRight, CheckCircle2, KeyRound, Server, ShieldCheck, TestTube2 } from "lucide-react";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

export default function DocsCreateMcpServersPage() {
  return (
    <PageContainer>
      <PageHeader
        title="Create MCP Servers"
        description="Register an MCP server, verify its connection, and submit it for review so others can install it."
        actions={
          <Button asChild>
            <Link to="/mcp-servers/register">
              Register Server
              <ArrowRight className="size-4" />
            </Link>
          </Button>
        }
      />

      <div className="grid gap-6 md:grid-cols-2">
        <Card>
          <CardHeader>
            <Server className="text-muted-foreground mb-2 size-5" />
            <CardTitle className="text-lg">1. Server details</CardTitle>
            <CardDescription>
              Provide the server name, endpoint URL, and a description. The name must be unique in
              the registry.
            </CardDescription>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader>
            <ShieldCheck className="text-muted-foreground mb-2 size-5" />
            <CardTitle className="text-lg">2. Authentication</CardTitle>
            <CardDescription>
              Choose None, OAuth, or API Key depending on how the upstream MCP server protects its
              endpoint.
            </CardDescription>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader>
            <TestTube2 className="text-muted-foreground mb-2 size-5" />
            <CardTitle className="text-lg">3. Test the connection</CardTitle>
            <CardDescription>
              Run the connection test to discover the tools the server exposes. Fix any
              authentication or networking errors before continuing.
            </CardDescription>
          </CardHeader>
        </Card>
        <Card>
          <CardHeader>
            <CheckCircle2 className="text-muted-foreground mb-2 size-5" />
            <CardTitle className="text-lg">4. Submit for review</CardTitle>
            <CardDescription>
              Submit the registration. A registry manager reviews the server metadata and approves
              or rejects it.
            </CardDescription>
          </CardHeader>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>Authentication options</CardTitle>
          <CardDescription>Pick the method that matches the upstream MCP server.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="space-y-2">
            <h3 className="flex items-center gap-2 text-sm font-semibold">
              <Server className="size-4" /> None
            </h3>
            <p className="text-muted-foreground text-sm">
              For public or network-restricted servers that do not require credentials.
            </p>
          </div>
          <div className="space-y-2">
            <h3 className="flex items-center gap-2 text-sm font-semibold">
              <ShieldCheck className="size-4" /> OAuth
            </h3>
            <p className="text-muted-foreground text-sm">
              MCP Relay discovers the server's authorization server metadata and performs the OAuth
              flow for each user.
            </p>
          </div>
          <div className="space-y-2">
            <h3 className="flex items-center gap-2 text-sm font-semibold">
              <KeyRound className="size-4" /> API Key
            </h3>
            <p className="text-muted-foreground text-sm">
              Supply the header name and value the server expects. The value is stored securely and
              never displayed again.
            </p>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Registration checklist</CardTitle>
        </CardHeader>
        <CardContent>
          <ul className="space-y-2 text-sm">
            {[
              "The endpoint is reachable over HTTPS (localhost is allowed for development).",
              "The name is unique and descriptive enough for users to recognize.",
              "The connection test succeeds and the expected tools are discovered.",
              "Authentication credentials are valid and scoped to the minimum required access.",
            ].map((item) => (
              <li key={item} className="flex items-start gap-2">
                <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-green-600" />
                {item}
              </li>
            ))}
          </ul>
          <div className="mt-4 flex flex-wrap gap-2">
            <Badge variant="secondary">Draft</Badge>
            <Badge variant="secondary">Pending review</Badge>
            <Badge variant="secondary">Published</Badge>
          </div>
        </CardContent>
      </Card>
    </PageContainer>
  );
}
