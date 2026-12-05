import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import {
  Bot as BotIcon,
  ChevronDown,
  ChevronUp,
  Loader2,
  Search,
  Server as ServerIcon,
} from "lucide-react";
import { api } from "@/lib/api";
import { parseError } from "@/lib/utils";
import { PageContainer, PageHeader, EmptyState } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";

interface ArdSearchResult {
  identifier: string;
  displayName: string;
  type: string;
  url: string;
  score: number;
  source: string;
  description?: string;
  capabilities?: string[];
  tags?: string[];
}

interface ArdSearchResponse {
  results: ArdSearchResult[];
  referrals: unknown[];
  pageToken: string;
}

interface ArdManifestEntry {
  identifier: string;
  displayName: string;
  description?: string;
  type: string;
  url: string;
  updatedAt?: string;
}

interface ArdManifest {
  entries: ArdManifestEntry[];
}

interface ServerCard {
  name: string;
  description: string;
  transport: string;
  capabilities: string[];
  representative_queries: string[];
}

const CARD_TYPE = "application/mcp-server-card+json";
const AGENT_CARD_TYPE = "application/agent-card+json";

function cardIdFromUrl(url: string): string | null {
  const marker = "/api/ard/servers/";
  const i = url.indexOf(marker);
  if (i < 0) return null;
  const rest = url.slice(i + marker.length);
  const end = rest.indexOf("/");
  return end < 0 ? rest : rest.slice(0, end);
}

/** Agent entry cards link to /api/ard/agents/{id}/card. */
function agentIdFromUrl(url: string): string | null {
  const marker = "/api/ard/agents/";
  const i = url.indexOf(marker);
  if (i < 0) return null;
  const rest = url.slice(i + marker.length);
  const end = rest.indexOf("/");
  return end < 0 ? rest : rest.slice(0, end);
}

function scoreBarClass(score: number): string {
  if (score >= 70) return "bg-green-500";
  if (score >= 40) return "bg-amber-500";
  return "bg-blue-500";
}

export function DiscoverPage() {
  const [queryText, setQueryText] = useState("");
  const [results, setResults] = useState<ArdSearchResult[] | null>(null);
  const [searching, setSearching] = useState(false);
  const [error, setError] = useState("");
  const [showManifest, setShowManifest] = useState(false);
  const [manifest, setManifest] = useState<ArdManifest | null>(null);
  const [manifestLoading, setManifestLoading] = useState(false);
  const [manifestError, setManifestError] = useState("");
  const [cards, setCards] = useState<Record<string, ServerCard | null>>({});
  const requestIdRef = useRef(0);

  const loadCard = useCallback((result: ArdSearchResult) => {
    const id = cardIdFromUrl(result.url);
    if (!id) return;
    void api
      .get<ServerCard>(`/api/ard/servers/${id}/card`)
      .then((card) => setCards((prev) => ({ ...prev, [id]: card })))
      .catch(() => setCards((prev) => ({ ...prev, [id]: null })));
  }, []);

  const runSearch = useCallback(
    (text: string) => {
      const trimmed = text.trim();
      const requestId = ++requestIdRef.current;
      setSearching(true);
      setError("");
      void api
        .post<ArdSearchResponse>("/api/ard/search", {
          query: { text: trimmed, filter: {} },
          pageSize: 10,
          pageToken: "",
        })
        .then((response) => {
          if (requestId !== requestIdRef.current) return;
          setResults(response.results ?? []);
          (response.results ?? []).forEach(loadCard);
        })
        .catch((err) => {
          if (requestId !== requestIdRef.current) return;
          setError(parseError(err) || "Search failed");
          setResults([]);
        })
        .finally(() => {
          if (requestId === requestIdRef.current) setSearching(false);
        });
    },
    [loadCard],
  );

  // Lazily fetch the manifest when the collapsible viewer is first opened.
  const loadManifest = useCallback(() => {
    setManifestLoading(true);
    setManifestError("");
    void api
      .request<ArdManifest>("/.well-known/ard.json", { method: "GET" })
      .then((m) => setManifest(m))
      .catch((err) => setManifestError(parseError(err) || "Failed to load ARD manifest"))
      .finally(() => setManifestLoading(false));
  }, []);

  useEffect(() => {
    if (showManifest && manifest === null && !manifestLoading && !manifestError) {
      loadManifest();
    }
  }, [showManifest, manifest, manifestLoading, manifestError, loadManifest]);

  return (
    <PageContainer>
      <PageHeader
        title="Discover"
        description="Ask in plain language what you need to do and find the MCP servers that can do it."
      />

      <Card>
        <CardContent className="pt-6">
          <form
            className="flex gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              runSearch(queryText);
            }}
          >
            <div className="relative flex-1">
              <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2" />
              <Input
                id="ard-search"
                className="pl-9"
                placeholder="What do you need to do?"
                value={queryText}
                onChange={(event) => setQueryText(event.target.value)}
                aria-label="What do you need to do?"
              />
            </div>
            <Button type="submit" disabled={searching}>
              {searching ? <Loader2 className="size-4 animate-spin" /> : null}
              Search
            </Button>
          </form>
          {error ? <p className="text-destructive mt-2 text-sm">{error}</p> : null}
        </CardContent>
      </Card>

      {results !== null && results.length === 0 && !searching && !error ? (
        <EmptyState
          icon={ServerIcon}
          title="No matching servers"
          description="Try different words, e.g. what the server should do for you."
        />
      ) : null}

      {results !== null && results.length > 0 ? (
        <div className="flex flex-col gap-3">
          {results.map((result) => {
            const id = cardIdFromUrl(result.url);
            const card = id ? cards[id] : undefined;
            const isAgent = result.type === AGENT_CARD_TYPE;
            const agentId = isAgent ? agentIdFromUrl(result.url) : null;
            const description = isAgent
              ? result.description || "No description provided."
              : card !== undefined && card !== null
                ? card.description || "No description provided."
                : null;
            const capabilities = isAgent
              ? (result.capabilities ?? [])
              : card !== undefined && card !== null
                ? card.capabilities
                : [];
            return (
              <Card key={result.identifier}>
                <CardContent className="flex flex-col gap-3 pt-4">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="flex items-start gap-3">
                      <div className="bg-muted text-muted-foreground flex size-10 shrink-0 items-center justify-center rounded-md">
                        {isAgent ? (
                          <BotIcon className="size-5" />
                        ) : (
                          <ServerIcon className="size-5" />
                        )}
                      </div>
                      <div>
                        <p className="font-medium">{result.displayName}</p>
                        <p className="text-muted-foreground text-xs break-all">
                          {result.identifier}
                        </p>
                      </div>
                    </div>
                    <Badge variant="secondary">
                      {result.type === CARD_TYPE ? "MCP server" : isAgent ? "Agent" : result.type}
                    </Badge>
                  </div>

                  {description ? (
                    <p className="text-muted-foreground text-sm">{description}</p>
                  ) : null}

                  {capabilities.length > 0 ? (
                    <div className="flex flex-wrap gap-1">
                      {capabilities.map((capability) => (
                        <Badge key={capability} variant="outline">
                          {capability}
                        </Badge>
                      ))}
                    </div>
                  ) : null}

                  {!isAgent &&
                  card !== undefined &&
                  card !== null &&
                  card.representative_queries.length > 0 ? (
                    <ul className="text-muted-foreground list-disc space-y-1 pl-5 text-sm">
                      {card.representative_queries.slice(0, 3).map((q) => (
                        <li key={q}>{q}</li>
                      ))}
                    </ul>
                  ) : null}

                  <div className="flex items-center gap-3">
                    <div className="h-2 min-w-40 flex-1 overflow-hidden rounded-full bg-muted">
                      <div
                        className={`h-full rounded-full ${scoreBarClass(result.score)}`}
                        style={{ width: `${Math.min(100, Math.max(0, result.score))}%` }}
                        aria-hidden
                      />
                    </div>
                    <span className="text-muted-foreground shrink-0 text-sm tabular-nums">
                      {Math.round(result.score)}%
                    </span>
                    {isAgent && agentId ? (
                      <Button asChild variant="outline" size="sm">
                        <Link to={`/grants?agent=${encodeURIComponent(agentId)}`}>
                          Connect agent
                        </Link>
                      </Button>
                    ) : null}
                    {!isAgent && id ? (
                      <Button asChild variant="outline" size="sm">
                        <Link to={`/admin/server-registry/servers/${id}`}>View server</Link>
                      </Button>
                    ) : null}
                  </div>
                </CardContent>
              </Card>
            );
          })}
        </div>
      ) : null}

      <Card>
        <CardContent className="pt-4">
          <button
            type="button"
            className="flex w-full items-center justify-between gap-2 text-left"
            onClick={() => setShowManifest((open) => !open)}
            aria-expanded={showManifest}
          >
            <span className="text-sm font-medium">Raw ARD manifest (/.well-known/ard.json)</span>
            {showManifest ? <ChevronUp className="size-4" /> : <ChevronDown className="size-4" />}
          </button>
          {showManifest ? (
            <div className="mt-3">
              {manifestLoading ? (
                <p className="text-muted-foreground flex items-center gap-2 text-sm">
                  <Loader2 className="size-4 animate-spin" /> Loading manifest...
                </p>
              ) : null}
              {manifestError ? <p className="text-destructive text-sm">{manifestError}</p> : null}
              {manifest ? (
                <pre className="bg-muted max-h-96 overflow-auto rounded-md p-3 text-xs">
                  {JSON.stringify(manifest, null, 2)}
                </pre>
              ) : null}
            </div>
          ) : null}
        </CardContent>
      </Card>
    </PageContainer>
  );
}
