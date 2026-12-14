import type { VersionCheckResult } from "$lib/api/schemas";

/**
 * True when a polled version check shows the supervisor finished the upgrade.
 *
 * A process that no longer reports an update has picked up the release. Dev
 * builds may not compare cleanly with the published version, so a changed
 * version also counts as a finished restart.
 */
export function serverRestartFinished(
  result: Pick<VersionCheckResult, "current_version" | "latest_version" | "update_available">,
  previousVersion: string,
): boolean {
  const current = result.current_version.trim();
  if (!current) return false;
  return !result.update_available || current !== previousVersion || current === result.latest_version.trim();
}
