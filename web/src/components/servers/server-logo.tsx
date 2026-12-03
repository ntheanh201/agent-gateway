import { useEffect, useState } from "react";
import { Server } from "lucide-react";
import { cn } from "@/lib/utils";
import type { McpServer } from "@/lib/types";

/** The uploaded logo, preferring the approved value over a pending edit. */
export function serverLogoUrl(server: McpServer): string | null {
  if (server.logo_url) return server.logo_url;
  const proposed = server.proposed_config?.logo_url;
  return typeof proposed === "string" ? proposed : null;
}

/**
 * Displays a server's uploaded logo when available. Servers without a logo
 * (or with a broken presigned URL) show a neutral server icon instead of the
 * product mark.
 */
export function ServerLogo({
  src,
  name,
  className,
}: {
  src?: string | null;
  name: string;
  className?: string;
}) {
  const [broken, setBroken] = useState(false);
  const [current, setCurrent] = useState(src ?? null);

  useEffect(() => {
    setBroken(false);
    setCurrent(src ?? null);
  }, [src]);

  if (!current || broken) {
    return (
      <div
        role="img"
        aria-label={`${name} logo`}
        className={cn(
          "bg-muted text-muted-foreground flex shrink-0 items-center justify-center rounded",
          className,
        )}
      >
        <Server className="h-1/2 w-1/2" strokeWidth={1.75} aria-hidden="true" />
      </div>
    );
  }

  return (
    <img
      src={current}
      alt={`${name} logo`}
      loading="lazy"
      className={cn("shrink-0 rounded object-contain", className)}
      onError={() => setBroken(true)}
    />
  );
}
