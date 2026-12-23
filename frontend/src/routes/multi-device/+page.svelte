<script lang="ts">
  import {
    api,
    connectSessionEvents,
    deleteDeviceSession,
    putPresenceBatch,
    type SessionEventPayload,
  } from "$lib/api/api";
  import type { APIDevice, Occupancy } from "$lib/api/schemas";
  import Slider from "$lib/components/ui/slider/slider.svelte";
  import * as Resizable from "$lib/components/ui/resizable/index.js";
  import { onMount, onDestroy } from "svelte";
  import { t } from "svelte-i18n";
  import AppHeader from "$lib/components/AppHeader.svelte";
  import ScreenAndroid from "$lib/components/scrcpy/screen-android.svelte";
  import PresenceBadge from "$lib/components/device/PresenceBadge.svelte";
  import DevicePropsValue from "$lib/components/device/DevicePropsValue.svelte";
  import AvatarStack from "$lib/components/AvatarStack.svelte";
  import { identityStore } from "$lib/stores/identity.svelte";
  import { deviceSessions } from "$lib/stores/device-sessions";
  import { alertStore } from "$lib/stores/alert.svelte";
  import {
    cancelDeviceProps,
    deviceProps,
    ensureDeviceProps,
    isDevicePropsLoading,
  } from "$lib/stores/device-props.svelte";
  import { isDeviceAvailable } from "$lib/utils/device-status";
  import { deviceType } from "$lib/utils/device-type";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Eye } from "lucide-svelte";

  const refreshIntervalMs = 5_000;
  const presenceRefreshIntervalMs = 30_000;

  async function fetchDevices(): Promise<APIDevice[]> {
    const res = await api.get("/api/v1/devices", {
      params: { platform: "android" },
    });
    // The master keeps devices of an offline slave in the list. Group control
    // cannot stream or acquire them, so keep them out of the selection. MYT
    // cloud phones run Android but stream over their own protocol, not scrcpy,
    // so keep them out of group control too.
    return res.data.filter(
      (device: APIDevice) =>
        isDeviceAvailable(device) &&
        device.platform === "android" &&
        deviceType(device.platform, deviceProps(device), device.id, device.device_type) !== "myt",
    );
  }

  async function refreshDevices() {
    const next = await fetchDevices();
    const available = new Set(next.map((device) => device.id));
    // A device that just went offline is dropped from the list: clear its stale
    // selection too, otherwise "select all" shows the wrong state and the main
    // pane stays in its selected layout without a stream.
    deviceIds = deviceIds.filter((id) => available.has(id));
    if (activatedDeviceId && !available.has(activatedDeviceId)) activatedDeviceId = null;
    devices = next;
  }

  let devices: APIDevice[] = $state([]);
  let deviceIds: string[] = $state([]);
  let activatedDeviceId: string | null = $state(null);
  let colCount = $state(4);
  let occupancy: Record<string, Occupancy> = $state({});
  // Devices the user switched to observing.
  let observedIds: Record<string, true> = $state({});
  let timers: Array<ReturnType<typeof setInterval>> = [];
  let sessionSubs: Record<string, { sessionId: string; close: () => void }> = {};

  const mineId = $derived(identityStore.me?.id ?? "");

  function modeFor(deviceId: string): "control" | "readonly" {
    return observedIds[deviceId] ? "readonly" : "control";
  }

  function stopSubscription(deviceId: string) {
    const current = sessionSubs[deviceId];
    if (current) {
      delete sessionSubs[deviceId];
      current.close();
      deviceSessions.removeBySession(current.sessionId);
    }
  }

  function handleSessionTerminated(deviceId: string, sessionId: string, event: SessionEventPayload) {
    const current = sessionSubs[deviceId];
    if (current && current.sessionId !== sessionId) return;
    stopSubscription(deviceId);
    deviceSessions.removeBySession(sessionId);
    if (occupancy[deviceId]?.session_id === sessionId) {
      const next = { ...occupancy };
      delete next[deviceId];
      occupancy = next;
    }
    deviceIds = deviceIds.filter((id) => id !== deviceId);
    delete observedIds[deviceId];
    if (activatedDeviceId === deviceId) activatedDeviceId = null;
    if (event.type === "session_ended") {
      const name = event.by?.name ?? $t("presence.someone");
      alertStore.warning(
        event.reason === "preempted"
          ? $t("presence.preemptedToast", { values: { name } })
          : $t("presence.sessionEnded"),
      );
    }
  }

  function ensureSubscription(deviceId: string, occ: Occupancy) {
    const sessionId = occ.session_id;
    if (!sessionId) return;
    const current = sessionSubs[deviceId];
    if (current?.sessionId === sessionId) {
      deviceSessions.set({ sessionId, deviceId, mode: occ.mode, occupancy: occ });
      return;
    }
    current?.close();
    deviceSessions.set({ sessionId, deviceId, mode: occ.mode, occupancy: occ });
    const close = connectSessionEvents(sessionId, {
      onEvent: (event) => {
        if (event.session_id && event.session_id !== sessionId) return;
        if (event.type === "session" && event.occupancy) {
          occupancy = { ...occupancy, [deviceId]: event.occupancy };
          deviceSessions.set({
            sessionId,
            deviceId,
            mode: event.occupancy.mode ?? event.mode,
            occupancy: event.occupancy,
          });
          return;
        }
        if (event.type === "session_updated" && event.occupancy) {
          occupancy = { ...occupancy, [deviceId]: event.occupancy };
          deviceSessions.set({
            sessionId,
            deviceId,
            mode: event.occupancy.mode ?? event.mode,
            occupancy: event.occupancy,
          });
          return;
        }
        if (event.type === "session_ended" || event.type === "error") {
          handleSessionTerminated(deviceId, sessionId, event);
        }
      },
    });
    sessionSubs[deviceId] = { sessionId, close };
  }

  function applyOccupancy(updates: Record<string, Occupancy>) {
    occupancy = { ...occupancy, ...updates };
    for (const [deviceId, occ] of Object.entries(updates)) {
      ensureSubscription(deviceId, occ);
    }
  }

  async function refreshPresence() {
    const known = new Set(devices.map((device) => device.id));
    const ids = new Set(Array.from(deviceIds).filter((id) => known.has(id)));
    if (activatedDeviceId && known.has(activatedDeviceId)) ids.add(activatedDeviceId);
    if (ids.size === 0) return;
    try {
      const entries = Object.fromEntries(
        Array.from(ids).map((id) => [id, { mode: modeFor(id) as "control" | "readonly" }]),
      );
      applyOccupancy(await putPresenceBatch(entries));
    } catch (e) {
      console.error("failed to refresh group presence", e);
    }
  }

  async function observe(deviceId: string) {
    observedIds[deviceId] = true;
    try {
      applyOccupancy(await putPresenceBatch({ [deviceId]: { mode: "readonly" } }));
    } catch (e) {
      console.error("failed to observe device", e);
    }
  }

  async function activate(deviceId: string) {
    delete observedIds[deviceId];
    activatedDeviceId = deviceId;
    await refreshPresence();
  }

  function toggleAll(event: Event) {
    const checked = (event.target as HTMLInputElement).checked;
    if (checked) {
      deviceIds = devices.map((d) => d.id);
    } else {
      deviceIds = [];
    }
  }

  function isBusy(deviceId: string): boolean {
    return occupancy[deviceId]?.state === "busy";
  }

  // Acquire sessions for newly selected/activated devices as soon as the
  // selection changes; screens wait for the session before mounting.
  let lastPresenceKey = "";
  $effect(() => {
    const key = `${deviceIds.join("\u0000")}#${activatedDeviceId ?? ""}`;
    if (key === lastPresenceKey) return;
    lastPresenceKey = key;
    if (deviceIds.length > 0 || activatedDeviceId) void refreshPresence();
  });

  // Releasing sessions for unchecked devices keeps the devices available to
  // others instead of waiting for the idle timeout. The session event
  // WebSocket is the liveness proof while selected.
  let previousSelection: string[] = [];
  $effect(() => {
    const current = [...deviceIds];
    const removed = previousSelection.filter((id) => !current.includes(id));
    previousSelection = current;
    for (const id of removed) {
      const sessionId = occupancy[id]?.session_id ?? sessionSubs[id]?.sessionId;
      stopSubscription(id);
      if (sessionId) void deleteDeviceSession(id, sessionId).catch(() => {});
      delete observedIds[id];
      if (occupancy[id]) {
        const next = { ...occupancy };
        delete next[id];
        occupancy = next;
      }
    }
  });

  // The list only carries the serial, so model/product are read per device in
  // the background and cached in the browser.
  $effect(() => {
    ensureDeviceProps(devices);
  });

  onMount(async () => {
    await identityStore.ensure();
    await refreshDevices();
    await refreshPresence();
    timers.push(
      setInterval(async () => {
        await refreshDevices();
      }, refreshIntervalMs),
      setInterval(() => {
        if (typeof document !== "undefined" && document.hidden) return;
        void refreshPresence();
      }, presenceRefreshIntervalMs),
    );
  });

  onDestroy(() => {
    for (const timer of timers) clearInterval(timer);
    timers = [];
    cancelDeviceProps();
    for (const id of Object.keys(sessionSubs)) stopSubscription(id);
  });
</script>

{#snippet myphone(device: APIDevice)}
  <div class="inline-block p-2 relative" style={`width: calc(1/${colCount}*100%);`}>
    {#if isBusy(device.id)}
      <div
        class="aspect-[9/16] w-full rounded-md border border-border bg-muted/60 flex flex-col items-center justify-center gap-2 p-2">
        <AvatarStack occupants={occupancy[device.id]?.occupants ?? []} {mineId} size={24} max={3} />
        <span class="text-center text-xs text-muted-foreground">{$t("presence.state.busy")}</span>
        {#if occupancy[device.id]?.can_observe}
          <Button size="sm" variant="outline" onclick={() => observe(device.id)}>
            <Eye class="size-4 mr-1" />
            {$t("presence.observeOnly")}
          </Button>
        {/if}
      </div>
    {:else}
      {#if activatedDeviceId === device.id}
        <div class="opacity-50 pointer-events-none absolute inset-0 bg-muted flex items-center justify-center z-10">
          {$t("multi.using")}
        </div>
      {/if}
      {#if occupancy[device.id]?.session_id}
        <ScreenAndroid
          maxFps={5}
          maxSize={512}
          deviceId={device.id}
          control={false}
          showToolbar={false}
          onclick={() => void activate(device.id)} />
      {:else}
        <div
          class="aspect-[9/16] w-full rounded-md border border-border bg-muted/60 flex items-center justify-center p-2 text-center text-xs text-muted-foreground">
          {$t("presence.acquiring")}
        </div>
      {/if}
    {/if}
  </div>
{/snippet}

<div class="flex flex-col h-full bg-background">
  <AppHeader active="groupControl" />
  <div class="flex flex-1 min-h-0 overflow-hidden">
    <aside class="w-64 bg-background border-r border-border overflow-y-auto shadow-sm">
      <div class="p-4">
        <div class="mb-4 pb-3 border-b border-border">
          <label
            class="flex items-center gap-2 text-sm font-medium text-foreground cursor-pointer hover:text-foreground transition-colors">
            <input
              type="checkbox"
              checked={deviceIds.length === devices.length && devices.length > 0}
              onchange={toggleAll}
              class="w-4 h-4 accent-primary rounded border-input focus:ring-2 focus:ring-ring cursor-pointer" />
            <span>{$t("multi.selectAll", { values: { count: devices.length } })}</span>
          </label>
        </div>
        <div class="space-y-2">
          {#each devices as device}
            <div class="rounded-lg p-3 hover:bg-muted transition-colors">
              <label class="flex items-start gap-2 cursor-pointer">
                <input
                  type="checkbox"
                  value={device.id}
                  bind:group={deviceIds}
                  class="w-4 h-4 accent-primary rounded border-input focus:ring-2 focus:ring-ring cursor-pointer mt-0.5" />
                <div class="flex-1">
                  <div class="text-sm font-medium text-foreground">
                    <DevicePropsValue
                      value={deviceProps(device).model}
                      loading={isDevicePropsLoading(device)} />
                  </div>
                  <div class="text-xs text-muted-foreground mt-0.5">
                    {device.id}
                  </div>
                  {#if device.occupancy}
                    <div class="mt-1">
                      <PresenceBadge occupancy={device.occupancy} {mineId} showAvatars={false} />
                    </div>
                  {/if}
                </div>
              </label>
            </div>
          {/each}
        </div>
      </div>
    </aside>

    <main class="flex-1 overflow-auto bg-muted/40">
      {#if deviceIds.length === 0}
        <div class="flex items-center justify-center h-full">
          <div class="text-center">
            <div class="text-muted-foreground mb-2">
              <svg class="w-16 h-16 mx-auto" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                <path
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  stroke-width="2"
                  d="M12 18h.01M8 21h8a2 2 0 002-2V5a2 2 0 00-2-2H8a2 2 0 00-2 2v14a2 2 0 002 2z" />
              </svg>
            </div>
            <p class="text-muted-foreground text-lg font-medium">{$t("multi.noSelected")}</p>
            <p class="text-muted-foreground/70 text-sm mt-1">{$t("multi.selectHint")}</p>
          </div>
        </div>
      {:else}
        <Resizable.PaneGroup direction="horizontal" class="h-full">
          <Resizable.Pane>
            {#if activatedDeviceId}
              {#key activatedDeviceId}
                {#if isBusy(activatedDeviceId)}
                  <div class="flex h-full w-full flex-col items-center justify-center gap-3">
                    <AvatarStack occupants={occupancy[activatedDeviceId]?.occupants ?? []} {mineId} size={32} max={4} />
                    <span class="text-sm text-muted-foreground">{$t("presence.state.busy")}</span>
                  </div>
                {:else if occupancy[activatedDeviceId]?.session_id}
                  <!-- The focused preview keeps the toolbar next to its screen;
                       the thumbnails above render without one. -->
                  <ScreenAndroid
                    maxFps={30}
                    maxSize={1024}
                    deviceId={activatedDeviceId}
                    control={!observedIds[activatedDeviceId]}
                    class="h-full w-full" />
                {:else}
                  <div class="flex h-full w-full items-center justify-center text-sm text-muted-foreground">
                    {$t("presence.acquiring")}
                  </div>
                {/if}
              {/key}
            {/if}
          </Resizable.Pane>
          <Resizable.Handle withHandle />
          <Resizable.Pane>
            <div class="flex items-center ml-2 gap-4">
              <Slider type="single" bind:value={colCount} min={1} max={10} step={1} class="w-100" />
              {colCount}
            </div>
            <div class="flex flex-wrap relative">
              {#each Array.from(deviceIds) as deviceId}
                {@const device = devices.find((d) => d.id === deviceId)}
                {#if device}
                  {@render myphone(device)}
                {/if}
              {/each}
            </div>
          </Resizable.Pane>
        </Resizable.PaneGroup>
      {/if}
    </main>
  </div>
</div>
