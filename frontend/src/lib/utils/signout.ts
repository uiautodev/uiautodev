export const DEFAULT_SIGNOUT_URL = "/oauth2/sign_out";

export function resolveSignoutURL(url: string | null | undefined): string {
  const trimmed = url?.trim();
  return trimmed ? trimmed : DEFAULT_SIGNOUT_URL;
}
