import type { Occupancy } from "$lib/api/schemas";

/**
 * Whether the current identity holds a control session on the device, so the
 * device page can offer a manual stop action.
 */
export function canStopUsing(occupancy: Occupancy | null | undefined): boolean {
  return occupancy?.mine === true && (occupancy.state === "mine" || occupancy.state === "shared");
}

export interface StopUsingOptions {
  /** Prevent new heartbeats from being scheduled. */
  stopHeartbeat: () => void;
  /** Resume heartbeats when the release fails and the page stays active. */
  startHeartbeat: () => void;
  /** Wait for any heartbeat request already sent to finish. */
  waitForHeartbeat: () => Promise<void>;
  /** Send DELETE /api/v1/devices/:id/presence. */
  release: () => Promise<void>;
  /** Mark the session as stopped before waiting or releasing. */
  setStopped: (stopped: boolean) => void;
  isReady: () => boolean;
}

/**
 * Stop renewing and release the current session without letting a heartbeat
 * that was already in flight re-create it after the DELETE.
 */
export async function stopUsingSession(options: StopUsingOptions): Promise<void> {
  const { stopHeartbeat, startHeartbeat, waitForHeartbeat, release, setStopped, isReady } = options;
  setStopped(true);
  stopHeartbeat();
  try {
    await waitForHeartbeat();
    await release();
  } catch (e) {
    setStopped(false);
    if (isReady()) startHeartbeat();
    throw e;
  }
}
