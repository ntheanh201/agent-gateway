import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { ArrowDown, ArrowUp, Loader2, Pencil, Search, TriangleAlert, Trash2 } from "lucide-react";
import { api } from "@/lib/api";
import { parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import type { RegistryServer } from "@/components/servers/types";

type SortKey = "name" | "auth_type" | "submitter_username" | "modified_at";
type SortDirection = "asc" | "desc";

const PAGE_SIZE = 10;

function AuthBadge({ authType }: { authType: string }) {
  if (authType === "apikey") {
    return <Badge className="border-transparent bg-green-100 text-green-800">API Key</Badge>;
  }
  if (authType === "oauth") {
    return <Badge className="border-transparent bg-blue-100 text-blue-800">OAuth</Badge>;
  }
  return <Badge className="border-transparent bg-gray-100 text-gray-800">None</Badge>;
}

function formatUpdatedAt(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString("en-US", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export default function RegistryManagePage() {
  const { hasCapability } = useRBAC();
  const [servers, setServers] = useState<RegistryServer[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [sortKey, setSortKey] = useState<SortKey>("modified_at");
  const [sortDirection, setSortDirection] = useState<SortDirection>("desc");
  const [page, setPage] = useState(1);
  const [pendingDelete, setPendingDelete] = useState<RegistryServer | null>(null);
  const [deleting, setDeleting] = useState(false);

  const canDelete = hasCapability(CAPABILITIES.MANAGE_REGISTRY);

  const loadServers = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const response = await api.get<{ servers: RegistryServer[] }>("/api/mcp/servers", {
        status: "published",
      });
      setServers(response.servers ?? []);
    } catch (err) {
      setError(parseError(err) || "Failed to fetch servers");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadServers();
  }, [loadServers]);

  const filtered = useMemo(() => {
    const needle = search.trim().toLowerCase();
    const matches = needle
      ? servers.filter(
          (server) =>
            server.name.toLowerCase().includes(needle) ||
            (server.description ?? "").toLowerCase().includes(needle) ||
            (server.submitter_username ?? "").toLowerCase().includes(needle),
        )
      : servers;
    return [...matches].sort((a, b) => {
      const left = String(a[sortKey] ?? "");
      const right = String(b[sortKey] ?? "");
      return sortDirection === "asc" ? left.localeCompare(right) : right.localeCompare(left);
    });
  }, [search, servers, sortDirection, sortKey]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE));
  const currentPage = Math.min(page, totalPages);
  const start = (currentPage - 1) * PAGE_SIZE;
  const paginated = filtered.slice(start, start + PAGE_SIZE);

  useEffect(() => {
    setPage(1);
  }, [search, sortKey, sortDirection]);

  function toggleSort(key: SortKey) {
    if (sortKey === key) {
      setSortDirection((direction) => (direction === "asc" ? "desc" : "asc"));
    } else {
      setSortKey(key);
      setSortDirection("asc");
    }
  }

  async function deleteServer() {
    if (!pendingDelete) return;
    setDeleting(true);
    try {
      await api.del(`/api/mcp/servers/${pendingDelete.id}`);
      setServers((prev) => prev.filter((server) => server.id !== pendingDelete.id));
      setPendingDelete(null);
    } catch (err) {
      setError(parseError(err) || "Failed to delete server");
    } finally {
      setDeleting(false);
    }
  }

  function sortIcon(key: SortKey) {
    if (sortKey !== key) return null;
    return sortDirection === "asc" ? (
      <ArrowUp className="size-3" />
    ) : (
      <ArrowDown className="size-3" />
    );
  }

  return (
    <PageContainer>
      <PageHeader
        title="Manage Approved Servers"
        description="View and manage all approved MCP servers in the registry."
        actions={
          <Button variant="outline" asChild>
            <Link to="/admin/server-registry/pending">Pending Approvals</Link>
          </Button>
        }
      />

      {loading ? (
        <div className="text-muted-foreground flex flex-col items-center gap-3 py-16">
          <Loader2 className="size-8 animate-spin" />
          <p className="text-sm">Loading servers...</p>
        </div>
      ) : (
        <>
          {error ? (
            <div
              role="alert"
              className="bg-destructive/15 border-destructive/20 text-destructive flex items-center gap-2 rounded-md border p-4 text-sm"
            >
              <TriangleAlert className="size-4" />
              {error}
            </div>
          ) : null}

          <Card>
            <CardHeader>
              <CardTitle>Approved Servers ({filtered.length})</CardTitle>
              <CardDescription>
                All servers that have been reviewed and approved for use.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="relative max-w-md">
                <Search className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
                <Input
                  value={search}
                  className="pl-9"
                  placeholder="Search servers by name, description, or submitter..."
                  aria-label="Search servers"
                  onChange={(event) => setSearch(event.target.value)}
                />
              </div>

              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>
                      <button
                        type="button"
                        className="flex items-center gap-1"
                        onClick={() => toggleSort("name")}
                      >
                        Name
                        {sortIcon("name")}
                      </button>
                    </TableHead>
                    <TableHead>
                      <button
                        type="button"
                        className="flex items-center gap-1"
                        onClick={() => toggleSort("auth_type")}
                      >
                        Auth Type
                        {sortIcon("auth_type")}
                      </button>
                    </TableHead>
                    <TableHead>
                      <button
                        type="button"
                        className="flex items-center gap-1"
                        onClick={() => toggleSort("submitter_username")}
                      >
                        Submitted By
                        {sortIcon("submitter_username")}
                      </button>
                    </TableHead>
                    <TableHead>
                      <button
                        type="button"
                        className="flex items-center gap-1"
                        onClick={() => toggleSort("modified_at")}
                      >
                        Updated At
                        {sortIcon("modified_at")}
                      </button>
                    </TableHead>
                    <TableHead>Actions</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {paginated.map((server) => (
                    <TableRow key={server.id}>
                      <TableCell>
                        <Link
                          to={`/admin/server-registry/servers/${server.id}`}
                          className="font-medium underline underline-offset-4"
                        >
                          {server.name}
                        </Link>
                        {server.description ? (
                          <p className="text-muted-foreground max-w-xs truncate text-sm">
                            {server.description}
                          </p>
                        ) : null}
                      </TableCell>
                      <TableCell>
                        <AuthBadge authType={server.auth_type} />
                      </TableCell>
                      <TableCell>
                        <p>{server.submitter_username || "Unknown"}</p>
                        <p className="text-muted-foreground text-sm">{server.submitter_email}</p>
                      </TableCell>
                      <TableCell className="text-sm">
                        {formatUpdatedAt(server.modified_at)}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <Button variant="outline" size="sm" asChild>
                            <Link to={`/admin/server-registry/servers/${server.id}`}>View</Link>
                          </Button>
                          <Button variant="outline" size="sm" asChild>
                            <Link to={`/mcp-servers/register?edit=${server.id}`}>
                              <Pencil />
                              Edit
                            </Link>
                          </Button>
                          {canDelete ? (
                            <Button
                              variant="destructive"
                              size="sm"
                              onClick={() => setPendingDelete(server)}
                            >
                              Delete
                            </Button>
                          ) : null}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>

              {paginated.length === 0 ? (
                <p className="text-muted-foreground py-6 text-center text-sm">
                  {search.trim()
                    ? "No servers match your search criteria."
                    : "No approved servers found."}
                </p>
              ) : null}

              {totalPages > 1 ? (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <p className="text-muted-foreground text-sm">
                    Showing {start + 1} to {Math.min(start + PAGE_SIZE, filtered.length)} of{" "}
                    {filtered.length} servers
                  </p>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={currentPage === 1}
                      onClick={() => setPage(currentPage - 1)}
                    >
                      Previous
                    </Button>
                    <span className="text-muted-foreground text-sm">
                      Page {currentPage} of {totalPages}
                    </span>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={currentPage === totalPages}
                      onClick={() => setPage(currentPage + 1)}
                    >
                      Next
                    </Button>
                  </div>
                </div>
              ) : null}
            </CardContent>
          </Card>
        </>
      )}

      <Dialog
        open={pendingDelete !== null}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Trash2 className="size-5" />
              Delete Server
            </DialogTitle>
            <DialogDescription>
              Are you sure you want to delete <strong>{pendingDelete?.name}</strong>?
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2 text-sm">
            <p className="text-destructive">
              <strong>Warning:</strong> This action will impact any active Profiles that have this
              server installed. Users will lose access to this server and its tools.
            </p>
            <p className="font-medium">This action cannot be undone.</p>
          </div>
          <DialogFooter>
            <Button variant="outline" disabled={deleting} onClick={() => setPendingDelete(null)}>
              Cancel
            </Button>
            <Button variant="destructive" disabled={deleting} onClick={() => void deleteServer()}>
              {deleting ? "Deleting..." : "Delete Server"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
