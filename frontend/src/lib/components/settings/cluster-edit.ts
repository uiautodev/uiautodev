import type { ClusterSlave, ClusterSlaveDirectConfig, ClusterSlaveUpdate } from "$lib/api/schemas.js";

export interface ClusterEditState {
  name: string;
  url: string;
  useBasicAuth: boolean;
  token: string;
  username: string;
  password: string;
  insecureTls: boolean;
}

export type ClusterEditErrorKey =
  | "cluster.nameRequired"
  | "cluster.duplicateName"
  | "cluster.directFieldsRequired"
  | "cluster.apiTokenRequired";

export type ClusterEditResult =
  | { ok: true; updates: ClusterSlaveUpdate }
  | { ok: false; errorKey: ClusterEditErrorKey };

function directCredentialsValid(slave: ClusterSlave, state: ClusterEditState): boolean {
  return state.useBasicAuth
    ? !!state.username.trim() && (!slave.has_token || !!state.password.trim())
    : !!slave.has_token || !!state.token.trim();
}

export function clusterNameExists(slaveId: string, name: string, slaves: ClusterSlave[]): boolean {
  const normalized = name.trim().toLowerCase();
  return slaves.some((item) => item.id !== slaveId && item.name.toLowerCase() === normalized);
}

export function canSaveClusterEdit(
  slave: ClusterSlave | null,
  state: ClusterEditState,
  slaves: ClusterSlave[] = [],
): boolean {
  if (!slave || !state.name.trim()) return false;
  if (clusterNameExists(slave.id, state.name, slaves)) return false;
  if (slave.mode !== "direct") return true;
  return !!state.url.trim() && directCredentialsValid(slave, state);
}

export function buildClusterEditUpdates(
  slave: ClusterSlave,
  state: ClusterEditState,
  slaves: ClusterSlave[],
): ClusterEditResult {
  const name = state.name.trim();
  if (!name) return { ok: false, errorKey: "cluster.nameRequired" };
  if (clusterNameExists(slave.id, name, slaves)) {
    return { ok: false, errorKey: "cluster.duplicateName" };
  }
  const updates: ClusterSlaveUpdate = { name };
  if (slave.mode !== "direct") return { ok: true, updates };

  if (!state.url.trim()) return { ok: false, errorKey: "cluster.directFieldsRequired" };
  if (!directCredentialsValid(slave, state)) return { ok: false, errorKey: "cluster.apiTokenRequired" };

  const direct: Partial<ClusterSlaveDirectConfig> = {
    url: state.url.trim(),
    insecure_tls: state.insecureTls,
  };
  if (state.useBasicAuth) {
    direct.token = "";
    direct.username = state.username.trim();
    direct.password = state.password;
  } else if (state.token.trim()) {
    direct.token = state.token.trim();
    if (!slave.has_token) {
      direct.username = "";
      direct.password = "";
    }
  }
  updates.direct = direct;
  return { ok: true, updates };
}
