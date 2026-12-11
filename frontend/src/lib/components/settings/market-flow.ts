import type { MarketAccount, MarketItem, MarketLoginStatus } from "$lib/api/schemas.js";

/** What the install button should do before calling the backend. */
export type MarketInstallPlan =
  | { type: "install" }
  | { type: "login" }
  | { type: "insufficient"; required: number; balance: number };

/**
 * Free plugins must stay installable without a market account, so only a paid
 * plugin that is not owned yet may require login or a balance check.
 */
export function planMarketInstall(
  item: Pick<MarketItem, "price_points" | "owned">,
  account: Pick<MarketAccount, "logged_in" | "points"> | null
): MarketInstallPlan {
  const price = item.price_points ?? 0;
  if (price <= 0 || item.owned) {
    return { type: "install" };
  }
  if (!account?.logged_in) {
    return { type: "login" };
  }
  if (account.points < price) {
    return { type: "insufficient", required: price, balance: account.points };
  }
  return { type: "install" };
}

/** Backend install failures the settings UI reacts to. */
export type MarketInstallFailure =
  | { type: "authExpired" }
  | { type: "loginRequired" }
  | { type: "insufficient"; required?: number; balance?: number }
  | { type: "failed" };

export function classifyMarketInstallError(error: unknown): MarketInstallFailure {
  const response = (
    error as {
      response?: {
        status?: number;
        data?: { data?: { balance?: number; required?: number } };
      };
    }
  )?.response;
  switch (response?.status) {
    case 401:
      return { type: "authExpired" };
    case 428:
      return { type: "loginRequired" };
    case 402: {
      const data = response.data?.data;
      return { type: "insufficient", required: data?.required, balance: data?.balance };
    }
    default:
      return { type: "failed" };
  }
}

/** What the login poller should do with one device-login status response. */
export type MarketLoginEvent =
  | { type: "poll" }
  | { type: "approved"; account?: MarketAccount }
  | { type: "expired" }
  | { type: "error"; message?: string }
  | { type: "idle" };

export function marketLoginEvent(status: MarketLoginStatus): MarketLoginEvent {
  switch (status.status) {
    case "pending":
      return { type: "poll" };
    case "approved":
      return { type: "approved", account: status.account };
    case "expired":
      return { type: "expired" };
    case "error":
      return { type: "error", message: status.error };
    default:
      return { type: "idle" };
  }
}
