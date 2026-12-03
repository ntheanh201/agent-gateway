import { CircleAlert } from "lucide-react";
import { Navigate, useSearchParams } from "react-router-dom";
import { useAuth } from "@/contexts/auth";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader } from "@/components/ui/card";
import { FullPageSpinner } from "@/components/ui/spinner";

export default function LoginPage() {
  const { authenticated, loading, login } = useAuth();
  const [searchParams] = useSearchParams();
  const error = searchParams.get("error");
  const message = searchParams.get("message");

  if (loading) return <FullPageSpinner />;
  if (authenticated) return <Navigate to="/" replace />;

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <Card className="w-full max-w-md">
        <CardHeader className="items-center gap-4 text-center">
          <div className="flex items-center justify-center gap-3">
            <img src="/logo.png" alt="MCP Relay" className="h-16 w-auto" />
            <span className="text-3xl font-bold tracking-tight">RELAY</span>
          </div>
          <CardDescription className="text-center">
            Sign in to your MCP control plane
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {error && message ? (
            <Alert variant="destructive" className="mb-4">
              <AlertDescription className="flex items-start gap-2">
                <CircleAlert className="mt-0.5 h-4 w-4 flex-shrink-0" />
                {message}
              </AlertDescription>
            </Alert>
          ) : null}
          <Button size="lg" className="w-full" onClick={login}>
            Sign in with SSO
          </Button>
          <p className="text-muted-foreground text-center text-sm">
            © {new Date().getFullYear()}{" "}
            <a href="/" className="underline underline-offset-4">
              MCP Relay
            </a>
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
