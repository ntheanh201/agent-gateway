import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, Loader2, Save } from "lucide-react";
import { api } from "@/lib/api";
import { parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/profiles/switch";
import { validateProfileName } from "@/components/profiles/validation";
import type { Profile } from "@/lib/types";

export default function ProfilesEditPage() {
  const { profileId = "" } = useParams<{ profileId: string }>();
  const navigate = useNavigate();
  const [profile, setProfile] = useState<Profile | null>(null);
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [isPublic, setIsPublic] = useState(false);
  const [nameTouched, setNameTouched] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const loadProfile = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const data = await api.get<{ profile: Profile }>(`/api/profiles/${profileId}`);
      setProfile(data.profile);
      setName(data.profile.name);
      setDescription(data.profile.description ?? "");
      setIsPublic(Boolean(data.profile.is_public));
    } catch (err) {
      setError(parseError(err) || "Failed to fetch profile");
    } finally {
      setLoading(false);
    }
  }, [profileId]);

  useEffect(() => {
    void loadProfile();
  }, [loadProfile]);

  const nameError = validateProfileName(name);
  const showNameError = nameTouched && nameError;
  const isDefault = profile?.name === "default";

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setNameTouched(true);
    if (nameError || !name) return;
    setSubmitting(true);
    setError("");
    try {
      await api.put<{ profile: Profile }>(`/api/profiles/${profileId}`, {
        name,
        description: description.trim() || undefined,
        is_public: isPublic,
      });
      navigate(`/profiles/${profileId}`);
    } catch (err) {
      setError(parseError(err) || "Failed to update profile");
    } finally {
      setSubmitting(false);
    }
  }

  if (loading) {
    return (
      <PageContainer>
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Spinner />
          Loading profile...
        </div>
      </PageContainer>
    );
  }

  if (!profile) {
    return (
      <PageContainer>
        <div className="mx-auto flex max-w-md flex-col items-center gap-4 py-16 text-center">
          <h2 className="text-2xl font-semibold">Profile not found</h2>
          <p className="text-muted-foreground text-sm">The requested profile could not be found.</p>
          <Button asChild variant="outline">
            <Link to="/profiles/manage">
              <ArrowLeft />
              Back to Profiles
            </Link>
          </Button>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        title="Edit Profile"
        description="Update your profile settings and visibility"
        actions={
          <Button variant="ghost" asChild>
            <Link to={`/profiles/${profileId}`}>
              <ArrowLeft />
              Back
            </Link>
          </Button>
        }
      />

      <Card>
        <CardHeader>
          <CardTitle>Profile Settings</CardTitle>
          <CardDescription>Modify your profile configuration below.</CardDescription>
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
                disabled={submitting || isDefault}
                aria-invalid={Boolean(showNameError)}
                className={showNameError ? "border-destructive" : undefined}
                onChange={(event) => {
                  setName(event.target.value);
                  setNameTouched(true);
                }}
                onBlur={() => setNameTouched(true)}
              />
              {showNameError ? <p className="text-destructive text-sm">{showNameError}</p> : null}
              <p className="text-muted-foreground text-sm">
                {isDefault
                  ? "The default profile name cannot be changed."
                  : "This name will be used as a URL identifier. Only letters, numbers, hyphens, and underscores are allowed."}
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

            <div className="flex items-start justify-between gap-4 rounded-md border p-4">
              <div className="space-y-1">
                <Label htmlFor="public">Make Public</Label>
                <p className="text-muted-foreground text-sm">
                  Public profiles can be viewed and used as templates by other users.
                </p>
              </div>
              <Switch
                id="public"
                checked={isPublic}
                onCheckedChange={setIsPublic}
                disabled={submitting}
              />
            </div>

            <div className="flex items-center gap-3">
              <Button type="submit" disabled={Boolean(nameError) || !name || submitting}>
                {submitting ? <Loader2 className="animate-spin" /> : <Save />}
                Save Changes
              </Button>
              <Button
                type="button"
                variant="outline"
                disabled={submitting}
                onClick={() => navigate(`/profiles/${profileId}`)}
              >
                Cancel
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </PageContainer>
  );
}
