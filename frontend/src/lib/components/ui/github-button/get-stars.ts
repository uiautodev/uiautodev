const DEFAULT_TIMEOUT_MS = 8000;
const DEFAULT_TTL_MS = 10 * 60 * 1000;

type StarsCacheEntry = { stars: number; expiresAt: number };

const cache = new Map<string, StarsCacheEntry>();
const inFlight = new Map<string, Promise<number | undefined>>();

/** Clear cached star counts and in-flight requests (used by tests). */
export function clearStarsCache(): void {
  cache.clear();
  inFlight.clear();
}

/**
 * Fetch the GitHub star count through ungh.cc so the button does not depend on
 * an authenticated GitHub API token or the anonymous 60-requests-per-hour
 * limit of api.github.com. Returns undefined when the request fails so the
 * caller can keep the icon-only state instead of showing a fake 0.
 */
export async function getStars({
  owner,
  repo,
  timeoutMs = DEFAULT_TIMEOUT_MS,
  ttlMs = DEFAULT_TTL_MS,
}: {
  owner: string;
  repo: string;
  timeoutMs?: number;
  ttlMs?: number;
}): Promise<number | undefined> {
  const key = `${owner}/${repo}`;
  const cached = cache.get(key);
  if (cached && cached.expiresAt > Date.now()) return cached.stars;

  const pending = inFlight.get(key);
  if (pending) return pending;

  // Start on a microtask so inFlight is populated before the request settles,
  // even if a test double throws synchronously.
  const request = Promise.resolve()
    .then(async () => {
      const response = await fetch(`https://ungh.cc/repos/${owner}/${repo}`, {
        signal: AbortSignal.timeout(timeoutMs),
      });
      if (!response.ok) return undefined;
      const data = (await response.json()) as { repo?: { stars?: unknown } };
      if (typeof data.repo?.stars !== "number") return undefined;
      cache.set(key, { stars: data.repo.stars, expiresAt: Date.now() + ttlMs });
      return data.repo.stars;
    })
    .catch(() => undefined)
    .finally(() => {
      inFlight.delete(key);
    });
  inFlight.set(key, request);
  return request;
}
