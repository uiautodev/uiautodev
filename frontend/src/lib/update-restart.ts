import type { VersionCheckResult } from "$lib/api/schemas";

/**
 * True when a polled version check shows the supervisor finished the upgrade.
 *
 * A process that no longer reports an update has picked up the release. Dev
 * builds may not compare cleanly with the published version, so a changed
 * version also counts as a finished restart.
 *
 * Without the version we were running before the quit there is nothing to
 * compare against; a still-available update is the only safe signal, and the
 * first successful response must not end the wait on its own.
 */
export function serverRestartFinished(
  result: Pick<VersionCheckResult, "current_version" | "latest_version" | "update_available">,
  previousVersion: string,
): boolean {
  const current = result.current_version.trim();
  if (!current) return false;
  if (!previousVersion) return !result.update_available;
  return !result.update_available || current !== previousVersion || current === result.latest_version.trim();
}
