import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Clock,
  Copy,
  Loader2,
  StopCircle,
  XCircle,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn, copyToClipboard } from "@/lib/utils";

export function Switch({
  id,
  checked,
  onCheckedChange,
  disabled,
  className,
  "aria-label": ariaLabel,
}: {
  id?: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
  className?: string;
  "aria-label"?: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      id={id}
      aria-checked={checked}
      aria-label={ariaLabel}
      disabled={disabled}
      onClick={() => onCheckedChange(!checked)}
      className={cn(
        "focus-visible:ring-ring/50 relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent shadow-xs transition-colors outline-none focus-visible:ring-[3px] disabled:cursor-not-allowed disabled:opacity-50",
        checked ? "bg-primary" : "bg-input",
        className,
      )}
    >
      <span
        className={cn(
          "bg-background pointer-events-none block size-4 rounded-full shadow-sm transition-transform",
          checked ? "translate-x-4" : "translate-x-0.5",
        )}
      />
    </button>
  );
}

export function CopyButton({
  value,
  label = "Copy",
  copiedLabel = "Copied!",
  variant = "outline",
  size = "sm",
  className,
}: {
  value: string;
  label?: string;
  copiedLabel?: string;
  variant?: ComponentProps<typeof Button>["variant"];
  size?: ComponentProps<typeof Button>["size"];
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timeout = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (timeout.current !== null) window.clearTimeout(timeout.current);
    },
    [],
  );

  const handleCopy = async () => {
    try {
      await copyToClipboard(value);
      setCopied(true);
      if (timeout.current !== null) window.clearTimeout(timeout.current);
      timeout.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      // Clipboard access can be unavailable; fail silently like the original UI.
    }
  };

  return (
    <Button
      type="button"
      variant={variant}
      size={size}
      className={className}
      onClick={() => void handleCopy()}
    >
      {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
      {label ? (
        <span>{copied ? copiedLabel : label}</span>
      ) : (
        <span className="sr-only">{copied ? copiedLabel : "Copy"}</span>
      )}
    </Button>
  );
}

export function CodeBlock({
  code,
  label,
  className,
  copyLabel,
}: {
  code: string;
  label?: string;
  className?: string;
  copyLabel?: string;
}) {
  return (
    <div className={cn("space-y-2", className)}>
      {label ? <p className="text-muted-foreground text-xs font-medium">{label}</p> : null}
      <div className="bg-foreground relative overflow-x-auto rounded-md p-3">
        <pre className="text-background font-mono text-xs whitespace-pre-wrap">{code}</pre>
        <div className="absolute top-2 right-2">
          <CopyButton
            value={code}
            label={copyLabel ?? ""}
            variant="ghost"
            size="icon"
            className="text-background hover:bg-background/20 hover:text-background"
          />
        </div>
      </div>
    </div>
  );
}

export function JsonEditor({
  id,
  label,
  value,
  onChange,
  invalid,
  placeholder,
  minHeight = "min-h-[180px]",
  disabled,
}: {
  id?: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  invalid: boolean;
  placeholder?: string;
  minHeight?: string;
  disabled?: boolean;
}) {
  return (
    <div className="space-y-2">
      <p className="text-sm font-medium">{label}</p>
      <textarea
        id={id}
        className={cn(
          "border-input focus-visible:border-ring focus-visible:ring-ring/50 w-full rounded-md border bg-transparent px-3 py-2 font-mono text-xs shadow-xs outline-none focus-visible:ring-[3px] disabled:cursor-not-allowed disabled:opacity-50",
          minHeight,
          invalid && "border-destructive",
        )}
        spellCheck={false}
        value={value}
        disabled={disabled}
        placeholder={placeholder}
        onChange={(event) => onChange(event.target.value)}
      />
      {invalid ? <p className="text-destructive text-xs">Invalid JSON</p> : null}
    </div>
  );
}

const STATUS_META: Record<
  string,
  { icon: typeof CheckCircle2; className: string; variant: ComponentProps<typeof Badge>["variant"] }
> = {
  completed: { icon: CheckCircle2, className: "text-primary", variant: "default" },
  failed: { icon: XCircle, className: "text-destructive", variant: "destructive" },
  running: { icon: Loader2, className: "text-primary animate-spin", variant: "secondary" },
  pending: { icon: Clock, className: "text-muted-foreground", variant: "outline" },
  stopped: { icon: StopCircle, className: "text-muted-foreground", variant: "outline" },
};

export function RunStatusIcon({
  status,
  className,
}: {
  status?: string | null;
  className?: string;
}) {
  const meta = status ? STATUS_META[status] : undefined;
  const Icon = meta?.icon ?? AlertTriangle;
  return (
    <Icon
      className={cn("size-4", meta?.className ?? "text-muted-foreground", className)}
      aria-hidden="true"
    />
  );
}

export function RunStatusBadge({ status }: { status?: string | null }) {
  const meta = status ? STATUS_META[status] : undefined;
  return (
    <Badge variant={meta?.variant ?? "outline"} className="capitalize">
      {status ?? "unknown"}
    </Badge>
  );
}

export function InlineError({ children }: { children: ReactNode }) {
  if (!children) return null;
  return (
    <p className="text-destructive flex items-start gap-1 text-sm" role="alert">
      <AlertTriangle className="mt-0.5 size-4 shrink-0" />
      <span>{children}</span>
    </p>
  );
}
