import { PageContainer, PageHeader } from "@/components/common/page-header";

export default function ActivityClientOverviewPage() {
  return (
    <PageContainer>
      <PageHeader
        title="Client Overview"
        description="Understand how OAuth clients use your profiles and MCP servers"
      />
      <div className="grid gap-4 md:grid-cols-3">
        {[0, 1, 2].map((index) => (
          <div
            key={index}
            className="bg-muted/50 flex min-h-32 items-center justify-center rounded-lg border p-4"
          >
            <span className="text-muted-foreground text-sm">
              {index === 0 ? "Client Overview Content" : "Client metrics coming soon"}
            </span>
          </div>
        ))}
      </div>
      <div className="bg-muted/50 flex min-h-[60vh] items-center justify-center rounded-lg border">
        <p className="text-muted-foreground text-xl">Client Overview Page</p>
      </div>
    </PageContainer>
  );
}
