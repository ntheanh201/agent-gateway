import { PageContainer, PageHeader } from "@/components/common/page-header";

export default function ActivityServerInsightsPage() {
  return (
    <PageContainer>
      <PageHeader
        title="Server Insights"
        description="Explore MCP server usage, tool activity, and installation trends"
      />
      <div className="grid gap-4 md:grid-cols-3">
        {[0, 1, 2].map((index) => (
          <div
            key={index}
            className="bg-muted/50 flex min-h-32 items-center justify-center rounded-lg border p-4"
          >
            <span className="text-muted-foreground text-sm">
              {index === 0 ? "Server Insights Content" : "Server metrics coming soon"}
            </span>
          </div>
        ))}
      </div>
      <div className="bg-muted/50 flex min-h-[60vh] items-center justify-center rounded-lg border">
        <p className="text-muted-foreground text-xl">Server Insights Page</p>
      </div>
    </PageContainer>
  );
}
