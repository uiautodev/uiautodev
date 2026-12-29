const SESSION_PREFIX = "s-";

/** Whether a route id is an explicit device session ID rather than a device ID. */
export function isSessionId(value: string): boolean {
  return value.startsWith(SESSION_PREFIX);
}

/**
 * Whether the current route is a device session link (/device/s-<id>, or its
 * embed variant). These links are bearer capabilities shared between users.
 */
export function isSessionRoute(routeId: string | null | undefined, id: string | undefined): boolean {
  if (!id || !isSessionId(id)) return false;
  return routeId === "/device/[id]" || routeId === "/device/[id]/embed";
}

/** Canonical page path for a session ID. */
export function sessionPath(sessionId: string): string {
  return `/device/${encodeURIComponent(sessionId)}`;
}

/** Canonical embed path for a session ID. */
export function sessionEmbedPath(sessionId: string): string {
  return `/device/${encodeURIComponent(sessionId)}/embed`;
}

/** Durable legacy embed path: each visitor acquires their own session. */
export function legacyEmbedPath(deviceId: string): string {
  return `/device/${encodeURIComponent(deviceId)}/embed`;
}

/** Replaces only the path part of the current document URL. */
export function replaceDocumentPath(path: string, search = window.location.search): void {
  window.history.replaceState(window.history.state, "", `${path}${search}`);
}
