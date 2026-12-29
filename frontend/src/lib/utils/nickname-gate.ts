import type { Me } from "$lib/api/schemas";
import type { EmbedMode } from "$lib/utils/embed";

// A hanging /api/v1/me must not keep the whole app behind the loading spinner.
// After this limit the layout renders the page; a late identity still arrives
// through the store and can raise the nickname gate at that point.
export const IDENTITY_WAIT_TIMEOUT_MS = 5000;

export interface NicknameGateInput {
  me: Me | null;
  desktop: boolean;
  embedMode: EmbedMode | null;
  identityChecked: boolean;
  /**
   * The address is a shared session link (/device/s-...). It carries the
   * applicant's permission, so an anonymous viewer joins with a nameless
   * identity instead of being asked for a nickname.
   */
  sharedSession?: boolean;
}

/**
 * Whether the app must block on the nickname dialog. The gate fails open when
 * /me failed (me === null) or never answered, and never applies to the desktop
 * client or a read-only embed. A control embed is a normal anonymous session,
 * so it still needs a name.
 */
export function nicknameRequired({ me, desktop, embedMode, identityChecked, sharedSession }: NicknameGateInput): boolean {
  if (!identityChecked || desktop) return false;
  if (sharedSession) return false;
  if (embedMode === "readonly") return false;
  if (!me || me.auth_required) return false;
  return me.anonymous && !me.nickname;
}

/**
 * Waits for the initial identity request but never longer than timeoutMs.
 * Rejections are treated as "answered": the gate must not lock the page when
 * /me fails.
 */
export async function waitForIdentity(request: Promise<unknown>, timeoutMs = IDENTITY_WAIT_TIMEOUT_MS): Promise<void> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await Promise.race([
      request.then(
        () => undefined,
        () => undefined,
      ),
      new Promise<void>((resolve) => {
        timer = setTimeout(resolve, timeoutMs);
      }),
    ]);
  } finally {
    if (timer !== undefined) clearTimeout(timer);
  }
}
