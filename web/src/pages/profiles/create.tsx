import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { Loader2, Plus } from "lucide-react";
import { api } from "@/lib/api";
import { parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import type { Profile } from "@/lib/types";
import { validateProfileName } from "@/components/profiles/validation";

export default function ProfilesCreatePage() {
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const nameError = validateProfileName(name);
  const showNameError = nameTouched && nameError;

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setNameTouched(true);
    if (nameError || !name) return;

    setSubmitting(true);
    setError("");
    try {
      await api.post<{ profile: Profile }>("/api/profiles", {
        name,
        description: description.trim() || undefined,
        is_public: false,
      });
      navigate("/profiles/manage");
    } catch (err) {
      setError(parseError(err) || "Failed to create profile");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <PageContainer>
      <PageHeader
        title="Create Profile"
        description="Create a new profile to organize your MCP server configurations, which will be combined into a single MCP Server."
      />

      <Card>
        <CardHeader>
          <CardTitle>Profile Details</CardTitle>
          <CardDescription>Configure your new profile settings below.</CardDescription>
        </CardHeader>
        <CardContent>
          {error ? (
            <div
              role="alert"
              className="bg-destructive/15 border-destructive/20 text-destructive mb-6 rounded-md border p-3 text-sm"
            >
              {error}
            </div>
          ) : null}

          <form onSubmit={handleSubmit} className="space-y-6" noValidate>
            <div className="space-y-2">
              <Label htmlFor="name">Profile Name</Label>
              <Input
                id="name"
                value={name}
                placeholder="e.g., development-setup"
                aria-invalid={Boolean(showNameError)}
                disabled={submitting}
                className={showNameError ? "border-destructive" : undefined}
                onChange={(event) => {
                  setName(event.target.value);
                  setNameTouched(true);
                }}
                onBlur={() => setNameTouched(true)}
              />
              {showNameError ? <p className="text-destructive text-sm">{showNameError}</p> : null}
              <p className="text-muted-foreground text-sm">
                This name will be used as a URL identifier. Only letters, numbers, hyphens, and
                underscores are allowed.
              </p>
            </div>

            <div className="space-y-2">
              <Label htmlFor="description">Description (Optional)</Label>
              <Textarea
                id="description"
                rows={3}
                value={description}
                placeholder="Describe what this profile is for..."
                disabled={submitting}
                onChange={(event) => setDescription(event.target.value)}
              />
              <p className="text-muted-foreground text-sm">
                Help others understand the purpose of this profile.
              </p>
            </div>

            <div className="flex items-center gap-3">
              <Button type="submit" disabled={Boolean(nameError) || !name || submitting}>
                {submitting ? <Loader2 className="animate-spin" /> : <Plus />}
                Create Profile
              </Button>
              <Button
                type="button"
                variant="outline"
                disabled={submitting}
                onClick={() => navigate("/profiles/manage")}
              >
                Cancel
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      <p className="text-muted-foreground text-sm">
        Once your profile is created, you can install MCP Servers into it via your{" "}
        <a href="/mcp-servers/list" className="text-primary hover:underline">
          registry
        </a>
        .
      </p>
    </PageContainer>
  );
}
