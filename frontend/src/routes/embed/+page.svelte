<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { page } from "$app/state";
  import { t } from "svelte-i18n";
  import { Smartphone } from "lucide-svelte";
  import * as Alert from "$lib/components/ui/alert/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import ScreenAndroid from "$lib/components/scrcpy/screen-android.svelte";
  import ScreenIos from "$lib/components/scrcpy/screen-ios.svelte";
  import ScreenHarmony from "$lib/components/scrcpy/screen-harmony.svelte";
  import ScreenDemo from "$lib/components/scrcpy/screen-demo.svelte";
  import {
    deleteDevicePresence,
    deleteDevicePresenceKeepalive,
    putPresenceBatch,
    subscribeDeviceList,
  } from "$lib/api/api";
  import type { APIDevice, Occupancy } from "$lib/api/schemas";
  import { identityStore } from "$lib/stores/identity.svelte";
  import { accessModeFor, parseEmbedParams } from "$lib/utils/embed";

  const { platform, mode, accessMode } = parseEmbedParams(page.url.searchParams);
  const heartbeatIntervalMs = 30_000;
  const readOnly = mode === "readonly";

  let devices = $state<APIDevice[]>([]);
  let occupancyById = $state<Record<string, Occupancy>>({});
  let loading = $state(true);
  let listError = $state<string | null>(null);
  let presenceError = $state(false);
  let identityReady = $state(false);

  const onlineDevices = $derived(devices.filter(isDeviceOnline));
  const presenceEnabled = $derived(identityStore.me?.presence_enabled !== false);
  // Read-only embeds hold a read-only session so the server rejects control even if
  // someone manipulates the page. Control mode lets the stream auto-acquire.
  const tracksPresence = $derived(identityReady && readOnly && presenceEnabled);

  let visibleIds: string[] = [];
  let acquiredKey = "";
  let heartbeat: ReturnType<typeof setInterval> | undefined;

  function isDeviceOnline(device: APIDevice): boolean {
    if (device.disabled) return false;
    return device.remote ? device.slave_online === true : true;
  }

  function applyIncremental(next: APIDevice[]): APIDevice[] {
    const existing = new Map(devices.map((device) => [device.id, device]));
    return next.map((device) => {
      const previous = existing.get(device.id);
      if (!previous) return device;
      if (JSON.stringify(previous) === JSON.stringify(device)) return previous;
      return { ...previous, ...device };
    });
  }

  async function syncPresence(ids: string[]) {
    if (ids.length === 0) return;
    try {
      const entries = Object.fromEntries(ids.map((id) => [id, { mode: accessModeFor(mode) }]));
      const result = await putPresenceBatch(entries);
      occupancyById = { ...occupancyById, ...result };
      presenceError = false;
    } catch (error) {
      console.error("failed to acquire embed read-only sessions", error);
      presenceError = true;
    }
  }

  function releaseAll() {
    for (const id of visibleIds) deleteDevicePresenceKeepalive(id);
  }

  function onPageHide() {
    releaseAll();
  }

  function onVisibilityChange() {
    if (typeof document === "undefined" || document.hidden || !tracksPresence) return;
    void syncPresence(onlineDevices.map((device) => device.id));
  }

  // The backend pushes the device list and only sends a message when it
  // changed, so the embed page does not poll the HTTP endpoint.
  $effect(() => {
    loading = true;
    return subscribeDeviceList(platform, {
      onDevices: (next) => {
        devices = applyIncremental(next);
        listError = null;
        loading = false;
      },
      onError: (message) => {
        listError = message;
        loading = false;
      },
    });
  });

  // Track every visible device so leaving the embed releases the session in
  // both modes, including the control session the stream auto-acquired.
  $effect(() => {
    const ids = onlineDevices.map((device) => device.id);
    const removed = visibleIds.filter((id) => !ids.includes(id));
    visibleIds = ids;
    for (const id of removed) {
      void deleteDevicePresence(id).catch(() => {});
      delete occupancyById[id];
    }
  });

  // Read-only embeds hold a read-only session for every visible device. Presence
  // also changes the device-list payload, so only a different device set needs
  // another batch; the heartbeat renews the sessions.
  $effect(() => {
    if (!tracksPresence) return;
    const ids = onlineDevices.map((device) => device.id);
    const key = ids.join("|");
    if (key === acquiredKey) return;
    acquiredKey = key;
    void syncPresence(ids);
  });

  function deviceState(device: APIDevice): "ready" | "acquiring" | "blocked" | "error" {
    if (!readOnly || !presenceEnabled) return "ready";
    const occupancy = occupancyById[device.id];
    if (!occupancy) return presenceError ? "error" : "acquiring";
    if (occupancy.state === "busy" || occupancy.state === "preempted") return "blocked";
    return "ready";
  }

  function occupantName(device: APIDevice): string {
    return occupancyById[device.id]?.occupants?.[0]?.name ?? "";
  }

  onMount(() => {
    // /me only decides whether occupancy applies, so the device list does not
    // wait for it; the read-only sessions start as soon as identity is known.
    void identityStore.ensure().finally(() => (identityReady = true));

    heartbeat = setInterval(() => {
      if (!tracksPresence) return;
      if (typeof document !== "undefined" && document.hidden) return;
      void syncPresence(onlineDevices.map((device) => device.id));
    }, heartbeatIntervalMs);

    window.addEventListener("pagehide", onPageHide);
    document.addEventListener("visibilitychange", onVisibilityChange);
  });

  onDestroy(() => {
    if (heartbeat) clearInterval(heartbeat);
    window.removeEventListener("pagehide", onPageHide);
    document.removeEventListener("visibilitychange", onVisibilityChange);
    releaseAll();
  });
</script>

<main class="min-h-full bg-background text-foreground">
  {#if loading && devices.length === 0}
    <div class="flex min-h-full flex-col items-center justify-center gap-3">
      <Spinner class="size-8" />
      <span class="text-sm text-muted-foreground">{$t("home.loading")}</span>
    </div>
  {:else if listError}
    <div class="p-4">
      <Alert.Root variant="destructive">
        <Alert.Title>{$t("home.errorTitle")}</Alert.Title>
        <Alert.Description>{listError}</Alert.Description>
      </Alert.Root>
    </div>
  {:else if onlineDevices.length === 0}
    <div class="flex min-h-full flex-col items-center justify-center gap-2 p-6 text-center">
      <Smartphone class="size-12 text-muted-foreground/60" />
      <p class="text-lg font-medium text-foreground">{$t("home.noDevices")}</p>
      <p class="text-sm text-muted-foreground">{$t("home.connectDevice")}</p>
    </div>
  {:else}
    <div class="grid grid-cols-[repeat(auto-fill,minmax(220px,1fr))] gap-3 p-3">
      {#each onlineDevices as device (device.id)}
        {@const state = deviceState(device)}
        <article class="flex min-w-0 flex-col overflow-hidden rounded-lg border border-border bg-card shadow-sm">
          <header class="flex shrink-0 items-center gap-2 border-b border-border px-3 py-2">
            <span class="size-2 shrink-0 rounded-full bg-emerald-500" aria-hidden="true"></span>
            <div class="min-w-0">
              <p class="truncate text-sm font-medium text-foreground">
                {device.props?.model || device.id}
              </p>
              <p class="truncate font-mono text-xs text-muted-foreground">
                {device.props?.serial || "N/A"}
              </p>
            </div>
            <span class="ml-auto shrink-0 text-xs text-muted-foreground">{$t("home.status.connected")}</span>
          </header>
          <div class="relative aspect-[9/16] w-full overflow-hidden bg-muted/40">
            {#if state === "ready"}
              {#if device.platform === "android"}
                <ScreenAndroid
                  deviceId={device.id}
                  control={accessMode === "control"}
                  maxFps={15}
                  maxSize={1024}
                  class="h-full w-full" />
              {:else if device.platform === "ios"}
                <ScreenIos
                  deviceId={device.id}
                  control={accessMode === "control"}
                  maxFps={15}
                  maxSize={1024}
                  class="h-full w-full" />
              {:else if device.platform === "harmony"}
                <ScreenHarmony
                  deviceId={device.id}
                  control={accessMode === "control"}
                  maxFps={15}
                  maxSize={1024}
                  class="h-full w-full" />
              {:else if device.platform === "demo"}
                <ScreenDemo
                  deviceId={device.id}
                  control={accessMode === "control"}
                  maxFps={15}
                  maxSize={1024}
                  class="h-full w-full" />
              {/if}
            {:else if state === "acquiring"}
              <div class="flex h-full flex-col items-center justify-center gap-2 p-3 text-center">
                <Spinner class="size-6" />
                <span class="text-xs text-muted-foreground">{$t("presence.acquiring")}</span>
              </div>
            {:else if state === "error"}
              <div class="flex h-full flex-col items-center justify-center gap-2 p-3 text-center">
                <span class="text-xs text-muted-foreground">{$t("presence.acquireError")}</span>
              </div>
            {:else}
              <div class="flex h-full flex-col items-center justify-center gap-2 p-3 text-center">
                <span class="text-sm font-medium text-foreground">{$t("presence.state.busy")}</span>
                {#if occupantName(device)}
                  <span class="text-xs text-muted-foreground">
                    {$t("presence.inUseBy", { values: { name: occupantName(device) } })}
                  </span>
                {/if}
              </div>
            {/if}
          </div>
        </article>
      {/each}
    </div>
  {/if}
</main>
