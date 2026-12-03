export const PROFILE_NAME_PATTERN = /^[a-zA-Z0-9_-]+$/;

export function validateProfileName(name: string): string {
  if (!name) return "Name is required";
  if (!PROFILE_NAME_PATTERN.test(name)) {
    return "Name must only contain letters, numbers, hyphens, and underscores";
  }
  return "";
}
