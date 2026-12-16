<script lang="ts">
  import { onDestroy, onMount, type Snippet } from "svelte";
  import { goto } from "$app/navigation";
  import { t } from "svelte-i18n";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import AvatarStack from "$lib/components/AvatarStack.svelte";
  import { deleteDevicePresence, deleteDevicePresenceKeepalive, putDevicePresence } from "$lib/api/api";
  import { alertStore } from "$lib/stores/alert.svelte";
  import { identityStore } from "$lib/stores/identity.svelte";
  import type { DeviceAccessMode, Occupancy } from "$lib/api/schemas";
  import { Eye, Lock, ShieldAlert } from "lucide-svelte";
  import { canStopUsing, stopUsingSession } from "./device-stop-using";

  let {
    deviceId,
    initialMode = "control",
    embedded = false,
    allowTakeover = true,
    onstate,
    children,
  }: {
    deviceId: string;
    initialMode?: DeviceAccessMode;
    /** Inside an iframe: no navigation back to the device list, no read-only banner. */
    embedded?: boolean;
    /** Whether a read-only session may ask for control of a busy device. */
    allowTakeover?: boolean;
    onstate?: (occupancy: Occupancy | null) => void;
    children: Snippet;
  } = $props();

  const heartbeatIntervalMs = 30_000;

  let occupancy = $state<Occupancy | null>(null);
  let mode = $state<DeviceAccessMode>("control");
  let ready = $state(false);
  let blocked = $state<Occupancy | null>(null);
  let error = $state("");
  let pending = $state(false);
  let stopping = $state(false);
  let stopped = $state(false);
  let alive = true;

  let heartbeat: ReturnType<typeof setInterval> | undefined;
  let heartbeatInFlight: Promise<void> | undefined;

  const mineId = $derived(identityStore.me?.id ?? "");
  // An embedded read-only page has no actions to offer when the device is busy.
  const embeddedReadOnly = $derived(embedded && !allowTakeover);
  const busyDescriptionKey = $derived(
    embeddedReadOnly
      ? "presence.busyEmbed"
      : blocked?.can_takeover
        ? "presence.busyDesc"
        : "presence.busyDescNoTakeover",
  );
  // With presence.allow_observers=false the server rejects every read-only
  // session (423) even when the device is idle, so "in use by someone else"
  // would be wrong: name the disabled observer policy instead. `mine` is true
  // when the device info request already auto-acquired a control session for
  // this page, which is not another controller either.
  const observersDisabled = $derived(blocked !== null && !blocked.can_observe && (!blocked.in_use || blocked.mine));

  function emit(next: Occupancy | null) {
    occupancy = next;
    onstate?.(next);
  }

  function stopHeartbeat() {
    if (heartbeat) {
      clearInterval(heartbeat);
      heartbeat = undefined;
    }
  }

  function readPresenceError(e: unknown): { status?: number; occupancy?: Occupancy } {
    const response = (e as { response?: { status?: number; data?: { data?: Occupancy } } }).response;
    const payload = response?.data?.data;
    const occupancy = payload && typeof payload === "object" && "state" in payload ? payload : undefined;
    return { status: response?.status, occupancy };
  }

  function handleError(e: unknown) {
    const { status, occupancy: next } = readPresenceError(e);
    if (status === 423 && next) {
      blocked = next;
      ready = false;
      emit(next);
      return;
    }
    if (status === 403 && next) {
      blocked = null;
      mode = "readonly";
      ready = true;
      emit(next);
      return;
    }
    if (status === 409) {
      const message = $t("presence.preemptedToast", {
        values: { name: next?.notice?.by?.name ?? $t("presence.someone") },
      });
      // An embedded page has nowhere to navigate back to, so show the reason.
      if (embedded) {
        error = message;
        ready = false;
        return;
      }
      alertStore.warning(message);
      goto("/");
      return;
    }
    error = e instanceof Error ? e.message : String(e);
    if (next) emit(next);
  }

  async function enter(nextMode: DeviceAccessMode, takeover = false) {
    if (pending) return;
    pending = true;
    error = "";
    try {
      const next = await putDevicePresence(deviceId, nextMode, takeover);
      mode = nextMode;
      blocked = null;
      ready = true;
      emit(next);
      startHeartbeat();
    } catch (e) {
      handleError(e);
    } finally {
      pending = false;
    }
  }

  function heartbeatOnce(): Promise<void> {
    if (!ready || stopped) return Promise.resolve();
    if (heartbeatInFlight) return heartbeatInFlight;
    const current = (async () => {
      try {
        const next = await putDevicePresence(deviceId, mode);
        if (stopped) return;
        emit(next);
      } catch (e) {
        if (stopped) return;
        handleError(e);
      }
    })();
    heartbeatInFlight = current;
    void current.then(
      () => {
        if (heartbeatInFlight === current) heartbeatInFlight = undefined;
      },
      () => {
        if (heartbeatInFlight === current) heartbeatInFlight = undefined;
      },
    );
    return current;
  }

  // The desktop app runs without device occupancy, so there is no session to
  // acquire and no heartbeat to renew: show the device right away. Observing
  // another user's session does not exist there either, so the requested mode
  // is always control.
  async function enterWithIdentity() {
    if (identityStore.loaded && identityStore.me?.presence_enabled === false) {
      ready = true;
      emit(null);
      return;
    }
    // Start /me and the presence handshake in parallel: /me only decides
    // whether occupancy applies, so a slow or hanging /me must not keep the
    // page on the acquiring spinner.
    const mePromise = identityStore.ensure();
    await enter(initialMode);
    const me = await mePromise;
    if (me?.presence_enabled === false) {
      // The desktop server ignores presence; drop the session state and
      // heartbeat so the UI never shows or renews an occupancy.
      stopHeartbeat();
      mode = "control";
      blocked = null;
      ready = true;
      emit(null);
    }
  }

  function startHeartbeat() {
    stopHeartbeat();
    heartbeat = setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      void heartbeatOnce();
    }, heartbeatIntervalMs);
  }

  // Manual stop: mark stopped and halt renewals first, wait for an in-flight
  // heartbeat so its PUT cannot land after the DELETE, then clear occupancy.
  export async function stopUsing(): Promise<boolean> {
    if (stopping || !canStopUsing(occupancy)) return false;
    stopping = true;
    try {
      await stopUsingSession({
        stopHeartbeat,
        startHeartbeat,
        waitForHeartbeat: () => heartbeatInFlight ?? Promise.resolve(),
        release: () => deleteDevicePresence(deviceId),
        setStopped: (value) => {
          stopped = value;
        },
        isReady: () => ready && alive,
      });
      blocked = null;
      emit(null);
      return true;
    } finally {
      stopping = false;
    }
  }

  function onVisibilityChange() {
    if (!document.hidden && ready) void heartbeatOnce();
  }

  function onPageHide() {
    deleteDevicePresenceKeepalive(deviceId);
  }

  onMount(() => {
    void enterWithIdentity();
    document.addEventListener("visibilitychange", onVisibilityChange);
    window.addEventListener("pagehide", onPageHide);
  });

  onDestroy(() => {
    alive = false;
    stopHeartbeat();
    document.removeEventListener("visibilitychange", onVisibilityChange);
    window.removeEventListener("pagehide", onPageHide);
    deleteDevicePresenceKeepalive(deviceId);
  });
</script>

<div class="flex min-h-0 flex-1 flex-col">
  {#if mode === "readonly" && ready && (!embedded || allowTakeover)}
    <div
      class="flex shrink-0 flex-wrap items-center gap-2 border-b border-amber-200 bg-amber-50 px-4 py-2 text-sm text-amber-900 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
      <Eye class="size-4" />
      <span class="font-medium">{$t("presence.readOnly")}</span>
      <span class="text-amber-800/80 dark:text-amber-200/70">{$t("presence.readOnlyDesc")}</span>
      <div class="ml-auto flex items-center gap-2">
        {#if occupancy?.occupants?.length}
          <AvatarStack occupants={occupancy.occupants} {mineId} size={20} max={3} />
        {/if}
        {#if occupancy?.can_takeover && allowTakeover}
          <Button size="sm" variant="outline" onclick={() => enter("control", true)} disabled={pending}>
            <Lock class="size-4 mr-1" />
            {$t("presence.requestControl")}
          </Button>
        {/if}
      </div>
    </div>
  {/if}

  <div class="flex min-h-0 flex-1">
    {#if !ready && blocked}
      <div class="flex w-full items-center justify-center p-6">
        <Card.Root class="w-full max-w-md">
          <Card.Header>
            <Card.Title class="flex items-center gap-2">
              <ShieldAlert class="text-amber-500" />
              {$t(observersDisabled ? "presence.observeDisabledTitle" : "presence.busyTitle")}
            </Card.Title>
            {#if !observersDisabled}
              <Card.Description>
                {$t("presence.inUseBy", {
                  values: { name: blocked.occupants?.[0]?.name ?? $t("presence.someone") },
                })}
              </Card.Description>
            {/if}
          </Card.Header>
          <Card.Content class="space-y-4">
            {#if observersDisabled}
              <p class="text-sm text-muted-foreground">{$t("presence.observeDisabledDesc")}</p>
            {:else if blocked.occupants?.length}
              <div class="flex items-center gap-3">
                <AvatarStack occupants={blocked.occupants} {mineId} size={32} max={4} />
                <span class="text-sm text-muted-foreground">{$t(busyDescriptionKey)}</span>
              </div>
            {:else}
              <p class="text-sm text-muted-foreground">{$t(busyDescriptionKey)}</p>
            {/if}
            {#if !embeddedReadOnly && !observersDisabled}
              <p class="text-xs text-muted-foreground">{$t("presence.freeHint")}</p>
            {/if}
          </Card.Content>
          <Card.Footer class="flex flex-wrap justify-end gap-2">
            {#if !embedded}
              <Button variant="outline" onclick={() => goto("/")}>{$t("presence.cancel")}</Button>
            {/if}
            {#if blocked.can_observe && !embeddedReadOnly}
              <Button variant="secondary" onclick={() => enter("readonly")} disabled={pending}>
                <Eye class="size-4 mr-1" />
                {$t("presence.observeOnly")}
              </Button>
            {/if}
            {#if blocked.can_takeover && allowTakeover}
              <Button onclick={() => enter("control", true)} disabled={pending}>
                <Lock class="size-4 mr-1" />
                {$t("presence.takeover")}
              </Button>
            {/if}
          </Card.Footer>
        </Card.Root>
      </div>
    {:else if error}
      <div class="flex w-full items-center justify-center p-6">
        <Card.Root class="w-full max-w-md">
          <Card.Header>
            <Card.Title>{$t("presence.acquireError")}</Card.Title>
            <Card.Description>{error}</Card.Description>
          </Card.Header>
          <Card.Footer class="justify-end gap-2">
            {#if !embedded}
              <Button variant="outline" onclick={() => goto("/")}>{$t("presence.cancel")}</Button>
            {/if}
            <Button onclick={() => enter(embedded ? initialMode : "control")} disabled={pending}>
              {$t("common.refresh")}
            </Button>
          </Card.Footer>
        </Card.Root>
      </div>
    {:else if !ready}
      <div class="flex w-full flex-col items-center justify-center gap-3">
        <Spinner class="size-8" />
        <span class="text-sm text-muted-foreground">{$t("presence.acquiring")}</span>
      </div>
    {:else}
      {@render children()}
    {/if}
  </div>
</div>
