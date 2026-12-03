import { useEffect, useMemo, useState } from "react";
import { ChevronDown, ChevronLeft, ChevronRight, ChevronUp, Search, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { Select } from "@/components/ui/select";
import { Switch } from "@/components/servers/switch";
import type { ToolMetadata } from "@/lib/types";

export interface ToolSelectorTool extends ToolMetadata {
  enabled?: boolean;
  isNew?: boolean;
}

function sanitizeQuery(value: string): string {
  return value.replace(/[<>'"&]/g, "").slice(0, 100);
}

function byteSize(value: string): string {
  const bytes = new TextEncoder().encode(value).length;
  if (bytes === 0) return "0b";
  if (bytes < 1024) return `${bytes}b`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)}kb`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)}mb`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)}gb`;
}

function schemaProperties(
  tool: ToolMetadata,
): { name: string; type: string; description: string; required: boolean }[] {
  const schema = tool.inputSchema as
    | {
        properties?: Record<string, { type?: string; description?: string }>;
        required?: string[];
      }
    | undefined;
  if (!schema?.properties) return [];
  return Object.entries(schema.properties).map(([name, value]) => ({
    name,
    type: value?.type ?? "unknown",
    description: value?.description ?? "",
    required: (schema.required ?? []).includes(name),
  }));
}

export function ToolSelector({
  tools,
  onToolToggle,
  onToggleAll,
  className,
}: {
  tools: ToolSelectorTool[];
  onToolToggle: (name: string, enabled: boolean) => void;
  onToggleAll?: (enabled: boolean) => void;
  className?: string;
}) {
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [pageSize, setPageSize] = useState(10);
  const [page, setPage] = useState(1);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});

  useEffect(() => {
    const timer = window.setTimeout(() => setQuery(search), 300);
    return () => window.clearTimeout(timer);
  }, [search]);

  useEffect(() => {
    setPage(1);
  }, [query, pageSize, tools]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return tools;
    return tools.filter((tool) => {
      if (tool.name.toLowerCase().includes(needle)) return true;
      if ((tool.description ?? "").toLowerCase().includes(needle)) return true;
      return schemaProperties(tool).some(
        (property) =>
          property.name.toLowerCase().includes(needle) ||
          property.description.toLowerCase().includes(needle),
      );
    });
  }, [tools, query]);

  const allToolsEnabled = tools.length > 0 && tools.every((tool) => tool.enabled !== false);
  const filteredEnabled = filtered.length > 0 && filtered.every((tool) => tool.enabled !== false);
  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  const start = (currentPage - 1) * pageSize;
  const visibleTools = filtered.slice(start, start + pageSize);

  if (!Array.isArray(tools)) {
    return <p className="text-destructive text-sm">Error: Invalid tools data</p>;
  }
  if (tools.length === 0) {
    return <p className="text-muted-foreground py-6 text-center text-sm">No tools available</p>;
  }

  return (
    <div className={cn("space-y-4", className)}>
      <div className="relative">
        <Search className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
        <Input
          value={search}
          role="searchbox"
          aria-label="Search tools by name, description, or parameters"
          placeholder="Search tools..."
          className="pr-10 pl-10"
          onChange={(event) => setSearch(sanitizeQuery(event.target.value))}
        />
        {search ? (
          <button
            type="button"
            aria-label="Clear search"
            className="text-muted-foreground hover:text-foreground absolute top-1/2 right-3 -translate-y-1/2"
            onClick={() => setSearch("")}
          >
            <X className="size-4" />
          </button>
        ) : null}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-4">
          <label htmlFor="allToolsToggle" className="flex items-center gap-2 text-sm">
            <Switch
              id="allToolsToggle"
              checked={allToolsEnabled}
              onCheckedChange={(checked) => onToggleAll?.(checked)}
            />
            Enable All Tools
          </label>
          {query.trim() && filtered.length < tools.length ? (
            <label htmlFor="filteredToolsToggle" className="flex items-center gap-2 text-sm">
              <Switch
                id="filteredToolsToggle"
                checked={filteredEnabled}
                onCheckedChange={(checked) => {
                  filtered.forEach((tool) => onToolToggle(tool.name, checked));
                }}
              />
              Enable Filtered ({filtered.length})
            </label>
          ) : null}
        </div>
        <div className="flex items-center gap-3">
          <span className="text-muted-foreground text-sm">
            {query.trim()
              ? filtered.length === 0
                ? "No tools"
                : `Showing ${start + 1}-${start + visibleTools.length} of ${filtered.length} tools (filtered from ${tools.length})`
              : `${tools.length} tools`}
          </span>
          {filtered.length > pageSize ? (
            <label className="text-muted-foreground flex items-center gap-1 text-sm">
              Show:
              <Select
                aria-label="Tools per page"
                value={String(pageSize)}
                className="h-8 w-16"
                onChange={(event) => setPageSize(Number(event.target.value))}
              >
                <option value="10">10</option>
                <option value="25">25</option>
                <option value="50">50</option>
              </Select>
            </label>
          ) : null}
        </div>
      </div>

      {filtered.length === 0 ? (
        <p className="text-muted-foreground text-center text-sm">
          No tools found for &quot;{query}&quot;.{" "}
          <button type="button" className="text-primary underline" onClick={() => setSearch("")}>
            Clear search
          </button>
        </p>
      ) : (
        <div className="space-y-2">
          {visibleTools.map((tool) => {
            const enabled = tool.enabled !== false;
            const properties = schemaProperties(tool);
            const description = tool.description ?? "";
            const truncated = description.length > 200;
            const isExpanded = Boolean(expanded[tool.name]);
            const displayDescription =
              truncated && !isExpanded ? `${description.slice(0, 200)}...` : description;
            return (
              <div
                key={tool.name}
                role="checkbox"
                aria-checked={enabled}
                aria-label={tool.name}
                tabIndex={0}
                className={cn(
                  "hover:bg-muted/50 cursor-pointer rounded-lg border p-3 transition-colors",
                  !enabled && "opacity-50",
                )}
                onClick={() => onToolToggle(tool.name, !enabled)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault();
                    onToolToggle(tool.name, !enabled);
                  }
                }}
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <code className="text-sm font-semibold">{tool.name}</code>
                      {tool.isNew ? <Badge variant="default">New</Badge> : null}
                    </div>
                    {displayDescription ? (
                      <p className="text-muted-foreground text-sm">
                        {displayDescription}{" "}
                        <span className="text-xs">({byteSize(description)})</span>
                        {truncated ? (
                          <button
                            type="button"
                            className="text-primary ml-1 text-xs hover:underline"
                            onClick={(event) => {
                              event.stopPropagation();
                              setExpanded((prev) => ({ ...prev, [tool.name]: !isExpanded }));
                            }}
                          >
                            {isExpanded ? "show less" : "show more"}
                          </button>
                        ) : null}
                      </p>
                    ) : null}
                  </div>
                  <span
                    aria-hidden="true"
                    className={cn(
                      "border-input pointer-events-none mt-1 flex size-4 shrink-0 items-center justify-center rounded-[4px] border",
                      enabled && "bg-primary border-primary text-primary-foreground",
                    )}
                  >
                    {enabled ? <span className="text-[10px] leading-none">✓</span> : null}
                  </span>
                </div>

                {properties.length > 0 ? (
                  <div
                    className="mt-2"
                    onClick={(event) => event.stopPropagation()}
                    onKeyDown={(event) => event.stopPropagation()}
                  >
                    <button
                      type="button"
                      className="text-muted-foreground flex items-center gap-1 text-xs"
                      aria-label={isExpanded ? "Collapse parameters" : "Expand parameters"}
                      onClick={() => setExpanded((prev) => ({ ...prev, [tool.name]: !isExpanded }))}
                    >
                      {isExpanded ? (
                        <ChevronUp className="size-3" />
                      ) : (
                        <ChevronDown className="size-3" />
                      )}
                      Parameters ({properties.length})
                    </button>
                    {isExpanded ? (
                      <div className="mt-2 space-y-1">
                        {properties.map((property) => (
                          <div
                            key={property.name}
                            className="flex flex-wrap items-center gap-2 text-xs"
                          >
                            <span className="font-medium">
                              {property.name}
                              {property.required ? (
                                <span
                                  className="text-destructive ml-0.5"
                                  title="Required parameter"
                                >
                                  *
                                </span>
                              ) : null}
                            </span>
                            <Badge variant="outline">{property.type}</Badge>
                            {property.description ? (
                              <span className="text-muted-foreground">{property.description}</span>
                            ) : null}
                          </div>
                        ))}
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}

      {filtered.length > pageSize ? (
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            aria-label="Go to previous page"
            className="text-muted-foreground hover:text-foreground flex items-center gap-1 text-sm disabled:opacity-40"
            disabled={currentPage === 1}
            onClick={() => setPage(currentPage - 1)}
          >
            <ChevronLeft className="size-4" />
            Previous
          </button>
          <span className="text-muted-foreground text-sm">
            Page {currentPage} of {totalPages}
          </span>
          <button
            type="button"
            aria-label="Go to next page"
            className="text-muted-foreground hover:text-foreground flex items-center gap-1 text-sm disabled:opacity-40"
            disabled={currentPage === totalPages}
            onClick={() => setPage(currentPage + 1)}
          >
            Next
            <ChevronRight className="size-4" />
          </button>
        </div>
      ) : null}
    </div>
  );
}
