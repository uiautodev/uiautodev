export type RelativeOnlineUnit =
  | "never"
  | "now"
  | "minutes"
  | "hours"
  | "days"
  | "months"
  | "years";

export interface RelativeOnlineParts {
  unit: RelativeOnlineUnit;
  count: number;
}

const neverOnline = (): RelativeOnlineParts => ({ unit: "never", count: 0 });

/**
 * Breaks the elapsed time since an ISO timestamp into the largest whole unit
 * used by the remote-node list ("5 分钟前在线", "2 小时前在线", ...). Empty
 * values and Go's zero time map to "never"; invalid timestamps return null.
 */
export function relativeOnlineParts(value: string, now = Date.now()): RelativeOnlineParts | null {
  if (!value) return neverOnline();
  const timestamp = Date.parse(value);
  if (Number.isNaN(timestamp)) return null;
  if (new Date(timestamp).getUTCFullYear() <= 1) return neverOnline();
  const seconds = Math.max(0, Math.floor((now - timestamp) / 1000));
  if (seconds < 60) return { unit: "now", count: 0 };
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return { unit: "minutes", count: minutes };
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return { unit: "hours", count: hours };
  const days = Math.floor(hours / 24);
  if (days < 30) return { unit: "days", count: days };
  const months = Math.floor(days / 30);
  if (months < 12) return { unit: "months", count: months };
  return { unit: "years", count: Math.floor(months / 12) };
}
