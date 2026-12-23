import type { DeviceAccessMode, Occupancy } from "$lib/api/schemas";

export interface DeviceSessionEntry {
  sessionId: string;
  deviceId: string;
  mode?: DeviceAccessMode;
  occupancy?: Occupancy | null;
}

/**
 * Active session IDs of the open device views. API calls for a device attach
 * the session header for the matching entry; closing/ending a view removes it.
 */
export const deviceSessions = {
  byDevice: {} as Record<string, DeviceSessionEntry>,
  bySession: {} as Record<string, DeviceSessionEntry>,

  set(entry: DeviceSessionEntry) {
    this.byDevice = { ...this.byDevice, [entry.deviceId]: entry };
    this.bySession = { ...this.bySession, [entry.sessionId]: entry };
  },

  updateOccupancy(sessionId: string, occupancy: Occupancy) {
    const current = this.bySession[sessionId];
    if (!current) return;
    const next = { ...current, mode: occupancy.mode ?? current.mode, occupancy };
    this.set(next);
  },

  removeByDevice(deviceId: string) {
    const current = this.byDevice[deviceId];
    if (!current) return;
    const byDevice = { ...this.byDevice };
    delete byDevice[deviceId];
    const bySession = { ...this.bySession };
    delete bySession[current.sessionId];
    this.byDevice = byDevice;
    this.bySession = bySession;
  },

  removeBySession(sessionId: string) {
    const current = this.bySession[sessionId];
    if (!current) return;
    const bySession = { ...this.bySession };
    delete bySession[sessionId];
    const byDevice = { ...this.byDevice };
    if (byDevice[current.deviceId]?.sessionId === sessionId) delete byDevice[current.deviceId];
    this.byDevice = byDevice;
    this.bySession = bySession;
  },

  forDevice(deviceId: string): DeviceSessionEntry | undefined {
    return this.byDevice[deviceId];
  },

  forSession(sessionId: string): DeviceSessionEntry | undefined {
    return this.bySession[sessionId];
  },
};
