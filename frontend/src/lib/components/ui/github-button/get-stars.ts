/**
 * Fetch the GitHub star count through ungh.cc so the button does not depend on
 * an authenticated GitHub API token or the anonymous 60-requests-per-hour
 * limit of api.github.com.
 */
export async function getStars({
  owner,
  repo,
  fallback = 0,
}: {
  owner: string;
  repo: string;
  fallback?: number;
}): Promise<number> {
  try {
    const response = await fetch(`https://ungh.cc/repos/${owner}/${repo}`);
    if (!response.ok) return fallback;
    const data = (await response.json()) as { repo?: { stars?: unknown } };
    return typeof data.repo?.stars === "number" ? data.repo.stars : fallback;
  } catch {
    return fallback;
  }
}
