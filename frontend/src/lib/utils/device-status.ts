import type { APIDevice } from "$lib/api/schemas";

// A device can be opened and acquired only while it is really usable. Remote
// devices stay in the master inventory after their slave disconnects, so they
// also need the slave-online flag instead of just being listed.
export function isDeviceAvailable(device: APIDevice): boolean {
  if (device.disabled) return false;
  return device.remote ? device.slave_online === true : true;
}
