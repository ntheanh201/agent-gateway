import { Shield } from "lucide-react";

export function AccessDenied({ message }: { message: string }) {
  return (
    <div className="flex flex-1 items-center justify-center py-24">
      <div className="text-center">
        <Shield className="text-muted-foreground mx-auto mb-4 size-12" />
        <h3 className="mb-2 text-lg font-medium">Access Denied</h3>
        <p className="text-muted-foreground">{message}</p>
      </div>
    </div>
  );
}
