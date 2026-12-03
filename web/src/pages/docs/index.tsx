import { Link } from "react-router-dom";
import { ArrowRight, BookOpen, FolderPlus, Plug, Server } from "lucide-react";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

const GUIDES = [
  {
    title: "Create a Profile",
    description: "Bundle servers and tools into a profile your MCP client can access.",
    href: "/docs/create-profile",
    icon: FolderPlus,
  },
  {
    title: "Use MCP Servers",
    description: "Connect a client, install servers, and use profiles end to end.",
    href: "/docs/use-mcp-servers",
    icon: Plug,
  },
  {
    title: "Create MCP Servers",
    description: "Register an MCP server, configure authentication, and publish it.",
    href: "/docs/create-mcp-servers",
    icon: Server,
  },
];

export default function DocsIndexPage() {
  return (
    <PageContainer>
      <PageHeader
        title="Documentation"
        description="Guides for setting up profiles, MCP servers, and client connections."
      />

      <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
        {GUIDES.map((guide) => (
          <Link key={guide.href} to={guide.href} className="group">
            <Card className="hover:border-primary/40 h-full transition-colors">
              <CardHeader>
                <div className="bg-muted text-muted-foreground mb-2 flex size-10 items-center justify-center rounded-md">
                  <guide.icon className="size-5" />
                </div>
                <CardTitle className="flex items-center justify-between gap-2 text-lg">
                  {guide.title}
                  <ArrowRight className="text-muted-foreground size-4 transition-transform group-hover:translate-x-0.5" />
                </CardTitle>
                <CardDescription>{guide.description}</CardDescription>
              </CardHeader>
              <CardContent>
                <span className="text-muted-foreground inline-flex items-center gap-1 text-xs">
                  <BookOpen className="size-3.5" />
                  Read guide
                </span>
              </CardContent>
            </Card>
          </Link>
        ))}
      </div>
    </PageContainer>
  );
}
