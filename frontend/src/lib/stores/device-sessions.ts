import { get, writable } from "svelte/store";
import type { DeviceAccessMode, Occupancy } from "$lib/api/schemas";

export interface DeviceSessionEntry {
  sessionId: string;
  deviceId: string;
  mode?: DeviceAccessMode;
  occupancy?: Occupancy | null;
}

export interface DeviceSessionsState {
  byDevice: Record<string, DeviceSessionEntry>;
  bySession: Record<string, DeviceSessionEntry>;
}

/**
 * Active session IDs of the open device views. API calls for a device attach
 * the session path for the matching entry; closing/ending a view removes it.
 * Backed by a Svelte store so stream URLs recompute when a session appears.
 */
const store = writable<DeviceSessionsState>({ byDevice: {}, bySession: {} });

function setEntry(entry: DeviceSessionEntry) {
  store.update((state) => ({
    byDevice: { ...state.byDevice, [entry.deviceId]: entry },
    bySession: { ...state.bySession, [entry.sessionId]: entry },
  }));
}

export const deviceSessions = {
  subscribe: store.subscribe,

  set(entry: DeviceSessionEntry) {
    setEntry(entry);
  },

  updateOccupancy(sessionId: string, occupancy: Occupancy) {
    const state = get(store);
    const current = state.bySession[sessionId];
    if (!current) return;
    setEntry({ ...current, mode: occupancy.mode ?? current.mode, occupancy });
  },

  removeByDevice(deviceId: string) {
    const state = get(store);
    const current = state.byDevice[deviceId];
    if (!current) return;
    const byDevice = { ...state.byDevice };
    delete byDevice[deviceId];
    const bySession = { ...state.bySession };
    delete bySession[current.sessionId];
    store.set({ byDevice, bySession });
  },

  removeBySession(sessionId: string) {
    const state = get(store);
    const current = state.bySession[sessionId];
    if (!current) return;
    const bySession = { ...state.bySession };
    delete bySession[sessionId];
    const byDevice = { ...state.byDevice };
    if (byDevice[current.deviceId]?.sessionId === sessionId) delete byDevice[current.deviceId];
    store.set({ byDevice, bySession });
  },

  forDevice(deviceId: string): DeviceSessionEntry | undefined {
    return get(store).byDevice[deviceId];
  },

  forSession(sessionId: string): DeviceSessionEntry | undefined {
    return get(store).bySession[sessionId];
  },
};
