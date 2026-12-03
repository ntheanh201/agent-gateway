import { Link } from "react-router-dom";
import { ArrowRight, CheckCircle2, FolderPlus, Server, ShieldCheck, UserPlus } from "lucide-react";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

const STEPS = [
  {
    icon: UserPlus,
    title: "1. Sign in to the platform",
    body: "Use Sign in with SSO on the login page. Your organization's identity provider creates your MCP Relay account automatically.",
  },
  {
    icon: FolderPlus,
    title: "2. Create the profile",
    body: "Open Profiles from the sidebar, then choose Create Profile. Give the profile a name and a short description, then save it. Profiles group the MCP servers you want to use together.",
  },
  {
    icon: Server,
    title: "3. Install MCP servers",
    body: "Open MCP Servers → Browse & Install, pick a published server and add it to your profile. Choose the authentication method the server requires, then test the connection.",
  },
  {
    icon: ShieldCheck,
    title: "4. Authorize your client",
    body: "Connect an MCP client to your profile endpoint. The client opens a consent screen where you choose the profile and approve access.",
  },
];

export default function DocsCreateProfilePage() {
  return (
    <PageContainer>
      <PageHeader
        title="Create a Profile"
        description="A profile bundles the MCP servers and tools that a client can access together."
        actions={
          <Button asChild>
            <Link to="/profiles/create">
              Create Profile
              <ArrowRight className="size-4" />
            </Link>
          </Button>
        }
      />

      <div className="grid gap-6 md:grid-cols-2">
        {STEPS.map((step) => (
          <Card key={step.title}>
            <CardHeader>
              <div className="bg-muted text-muted-foreground mb-2 flex size-10 items-center justify-center rounded-md">
                <step.icon className="size-5" />
              </div>
              <CardTitle className="text-lg">{step.title}</CardTitle>
              <CardDescription>{step.body}</CardDescription>
            </CardHeader>
          </Card>
        ))}
      </div>

      <Card>
        <CardHeader>
          <CardTitle>Profile endpoint</CardTitle>
          <CardDescription>
            Every profile exposes a Model Context Protocol endpoint that clients can connect to.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="bg-muted rounded-md p-4 font-mono text-sm">
            https://your-mcp-relay-host/api/profiles/&lt;profile-id&gt;/mcp
          </div>
          <div className="flex flex-wrap gap-2">
            <Badge variant="secondary">Streamable HTTP</Badge>
            <Badge variant="secondary">OAuth 2.1 + PKCE</Badge>
            <Badge variant="secondary">Tool-level permissions</Badge>
          </div>
          <p className="text-muted-foreground text-sm">
            After the profile is created you can copy the endpoint from the profile detail page and
            use it in any MCP-compatible client.
          </p>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>What you can do with a profile</CardTitle>
        </CardHeader>
        <CardContent>
          <ul className="space-y-2 text-sm">
            {[
              "Install multiple MCP servers and enable or disable individual tools.",
              "Share a profile publicly so others can copy it as a template.",
              "Deactivate a profile to set all of its server installations back to draft.",
              "Authorize clients per profile and revoke their access at any time.",
            ].map((item) => (
              <li key={item} className="flex items-start gap-2">
                <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-green-600" />
                {item}
              </li>
            ))}
          </ul>
        </CardContent>
      </Card>
    </PageContainer>
  );
}
