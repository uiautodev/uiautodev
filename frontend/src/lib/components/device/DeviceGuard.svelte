<script lang="ts">
  import { onDestroy, onMount, type Snippet } from "svelte";
  import { t } from "svelte-i18n";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import AvatarStack from "$lib/components/AvatarStack.svelte";
  import {
    acquireDeviceSession,
    connectSessionEvents,
    parseSessionError,
    updateDeviceSession,
    type SessionEventPayload,
  } from "$lib/api/api";
  import { alertStore } from "$lib/stores/alert.svelte";
  import { identityStore } from "$lib/stores/identity.svelte";
  import { deviceSessions } from "$lib/stores/device-sessions";
  import { isSessionId, legacyEmbedPath, replaceDocumentPath, sessionEmbedPath, sessionPath } from "$lib/utils/device-route";
  import type { DeviceAccessMode, Occupancy } from "$lib/api/schemas";
  import { Eye, Lock, ShieldAlert } from "lucide-svelte";

  export interface DeviceView {
    deviceId: string;
    sessionId: string;
    mode: DeviceAccessMode;
    occupancy: Occupancy;
  }

  let {
    routeId,
    requestedMode = "control",
    embedded = false,
    allowTakeover = true,
    onstate,
    onresolved,
    children,
  }: {
    /** Route parameter: session id (s-...) or legacy device id. */
    routeId: string;
    /** Mode requested by a legacy device-id address before a session exists. */
    requestedMode?: DeviceAccessMode;
    embedded?: boolean;
    allowTakeover?: boolean;
    onstate?: (occupancy: Occupancy | null) => void;
    onresolved?: (deviceId: string) => void;
    children: Snippet<[DeviceView]>;
  } = $props();

  let occupancy = $state<Occupancy | null>(null);
  let mode = $state<DeviceAccessMode>("readonly");
  let resolvedDeviceId = $state("");
  let sessionId = $state("");
  let ready = $state(false);
  let blocked = $state<Occupancy | null>(null);
  let unavailable = $state<string>("");
  let ended = $state<{ reason: string; deviceId?: string; invalid?: boolean } | null>(null);
  let error = $state("");
  let pending = $state(false);
  let loading = $state(true);

  let closeEvents: (() => void) | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let unmounted = false;
  let endedLocally = false;

  const mineId = $derived(identityStore.me?.id ?? "");
  // The occupancy is evaluated as the applicant for a shared link, so a viewer
  // must not offer owner-only actions.
  const sharedViewer = $derived(occupancy?.shared === true);
  const busyDescriptionKey = $derived(blocked?.can_takeover ? "presence.busyDesc" : "presence.busyDescNoTakeover");
  const observersDisabled = $derived(
    blocked !== null && !blocked.can_observe && (!blocked.in_use || blocked.mine),
  );
  const canRequestControl = $derived(
    ready &&
      !sharedViewer &&
      mode === "readonly" &&
      allowTakeover &&
      !embedded &&
      identityStore.me?.role !== "observer" &&
      occupancy !== null &&
      (!occupancy.in_use || occupancy.can_takeover),
  );

  function emit(next: Occupancy | null) {
    occupancy = next;
    onstate?.(next);
  }

  function legacyPath(deviceId: string): string {
    return embedded ? legacyEmbedPath(deviceId) : `/device/${encodeURIComponent(deviceId)}`;
  }

  function setActiveSession(deviceId: string, sid: string, next: Occupancy, nextMode?: DeviceAccessMode) {
    resolvedDeviceId = deviceId;
    sessionId = sid;
    const effectiveMode = nextMode ?? next.mode ?? "readonly";
    mode = effectiveMode;
    emit(next);
    deviceSessions.set({ sessionId: sid, deviceId, mode: effectiveMode, occupancy: next });
    onresolved?.(deviceId);
  }

  function stopEvents() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    if (closeEvents) {
      const close = closeEvents;
      closeEvents = null;
      close();
    }
  }

  function sessionReasonMessage(event: SessionEventPayload): string {
    const byName = event.by?.name;
    switch (event.reason) {
      case "preempted":
        return $t("presence.preemptedToast", { values: { name: byName ?? $t("presence.someone") } });
      case "stopped":
        return $t("presence.sessionStopped");
      case "expired":
        return $t("presence.sessionExpired");
      case "device_offline":
        return $t("presence.sessionDeviceOffline");
      default:
        return $t("presence.sessionEnded");
    }
  }

  function leaveDevicePage(message?: string, closeTab = false) {
    endedLocally = true;
    stopEvents();
    if (message) alertStore.warning(message);
    if (closeTab) {
      // Browsers only allow window.close() for tabs they consider script-opened;
      // if the tab cannot close itself, fall back to the device list.
      window.close();
      window.setTimeout(() => {
        window.location.href = "/";
      }, 150);
      return;
    }
    window.location.href = "/";
  }

  function handleSessionEndedEvent(event: SessionEventPayload) {
    const reason = event.reason ?? "ended";
    const deviceId = event.device_id ?? resolvedDeviceId;
    endedLocally = true;
    stopEvents();
    deviceSessions.removeBySession(sessionId || (routeId.startsWith("s-") ? routeId : ""));
    if (embedded) {
      ended = { reason, deviceId };
      ready = false;
      return;
    }
    const closeTab = event.reason === "stopped" || event.reason === "released";
    leaveDevicePage(sessionReasonMessage(event), closeTab);
  }

  function handleSocketError(event: SessionEventPayload) {
    if (event.code === "session_forbidden") {
      stopEvents();
      if (event.device_id) {
        window.location.replace(`${legacyPath(event.device_id)}${window.location.search}`);
        return;
      }
      ended = { reason: "forbidden", invalid: true };
      loading = false;
      return;
    }
    if (event.code === "session_ended" || event.code === "session_not_found") {
      stopEvents();
      deviceSessions.removeBySession(sessionId || routeId);
      ended = {
        reason: event.reason ?? event.code,
        deviceId: event.device_id,
        invalid: event.code === "session_not_found",
      };
      ready = false;
      loading = false;
      return;
    }
    ended = { reason: event.code ?? "error", invalid: true };
    loading = false;
    stopEvents();
  }

  function openSessionEvents(sid: string, reconnecting = false) {
    if (unmounted || endedLocally || !sid) return;
    if (closeEvents) {
      const previous = closeEvents;
      closeEvents = null;
      previous();
    }
    let opened = false;
    let stopped = false;
    const close = connectSessionEvents(sid, {
      onEvent: (event) => {
        if (event.type === "session") {
          opened = true;
          if (event.device_id && event.occupancy) {
            setActiveSession(event.device_id, sid, event.occupancy, event.mode);
            loading = false;
            ready = true;
          }
          return;
        }
        if (event.type === "session_updated") {
          if (event.occupancy) {
            const next = event.occupancy;
            emit(next);
            if (event.mode) mode = event.mode;
            deviceSessions.updateOccupancy(sid, next);
            if (resolvedDeviceId) {
              deviceSessions.set({ sessionId: sid, deviceId: resolvedDeviceId, mode: event.mode ?? mode, occupancy: next });
            }
            if (mode === "readonly") blocked = null;
          } else if (event.mode) {
            mode = event.mode;
          }
          return;
        }
        if (event.type === "session_ended") {
          handleSessionEndedEvent(event);
          return;
        }
        if (event.type === "error") {
          if (reconnecting && event.code === "session_not_found") {
            handleSocketError(event);
            return;
          }
          handleSocketError(event);
        }
      },
      onClose: () => {
        if (stopped) return;
        if (unmounted || endedLocally || ended) return;
        if (!opened && !reconnecting) {
          // Initial handshake failed without a structured error frame.
          if (!ready) {
            error = $t("presence.acquireError");
            loading = false;
          }
          return;
        }
        if (reconnectTimer) return;
        reconnectTimer = setTimeout(() => {
          reconnectTimer = null;
          openSessionEvents(sid, true);
        }, 1000);
      },
    });
    closeEvents = () => {
      stopped = true;
      close();
    };
  }

  function handleUpdateError(e: unknown) {
    const info = parseSessionError(e);
    if (info.status === 409) {
      leaveDevicePage(
        $t("presence.preemptedToast", {
          values: { name: info.occupancy?.notice?.by?.name ?? $t("presence.someone") },
        }),
      );
      return;
    }
    if (info.status === 410 || info.status === 404 || info.code === "session_ended" || info.code === "session_not_found") {
      endedLocally = true;
      stopEvents();
      deviceSessions.removeBySession(sessionId);
      if (embedded) {
        ended = { reason: info.occupancy?.notice?.reason ?? info.code ?? "ended", deviceId: resolvedDeviceId };
        ready = false;
      } else {
        leaveDevicePage($t("presence.sessionEnded"));
      }
      return;
    }
    if (info.status === 423 && info.occupancy) {
      blocked = info.occupancy;
      ready = false;
      emit(info.occupancy);
      return;
    }
    if (info.status === 403 && info.code === "readonly") {
      mode = "readonly";
      if (info.occupancy) emit(info.occupancy);
      alertStore.warning($t("presence.readonly"));
      return;
    }
    if (info.status === 403 && info.code === "session_not_owner") {
      alertStore.warning($t("presence.ownerOnly"));
      return;
    }
    alertStore.error(info.message || $t("presence.acquireError"));
  }

  async function requestControl() {
    if (pending || !resolvedDeviceId || !sessionId) return;
    pending = true;
    try {
      const takeover = occupancy?.can_takeover === true;
      const next = await updateDeviceSession(resolvedDeviceId, sessionId, { mode: "control", takeover });
      mode = next.mode ?? "control";
      blocked = null;
      emit(next);
      deviceSessions.set({ sessionId, deviceId: resolvedDeviceId, mode, occupancy: next });
    } catch (e) {
      handleUpdateError(e);
    } finally {
      pending = false;
    }
  }

  function readonlyFailureMessage(info: ReturnType<typeof parseSessionError>): string {
    switch (info.code) {
      case "device_busy":
        return $t("presence.unavailableBusy");
      case "observers_disabled":
        return $t("presence.observeDisabledDesc");
      case "device_not_found":
        return $t("presence.unavailableDeviceNotFound");
      case "session_forbidden":
        return $t("presence.sessionForbidden");
      default:
        return info.message || $t("presence.acquireError");
    }
  }

  function handleLegacyError(e: unknown, attemptedMode: DeviceAccessMode) {
    const info = parseSessionError(e);
    if (info.occupancy) emit(info.occupancy);
    if (attemptedMode === "readonly") {
      loading = false;
      ready = false;
      blocked = null;
      unavailable = readonlyFailureMessage(info);
      return;
    }
    if (info.status === 423 && info.occupancy) {
      blocked = info.occupancy;
      ready = false;
      return;
    }
    if (info.status === 403 && info.code === "readonly") {
      void acquireLegacy("readonly", false);
      return;
    }
    if (info.status === 409) {
      leaveDevicePage(
        $t("presence.preemptedToast", {
          values: { name: info.occupancy?.notice?.by?.name ?? $t("presence.someone") },
        }),
      );
      return;
    }
    error = info.message || $t("presence.acquireError");
    loading = false;
  }

  async function acquireLegacy(nextMode: DeviceAccessMode, takeover: boolean) {
    if (pending) return;
    pending = true;
    error = "";
    try {
      const next = await acquireDeviceSession(routeId, nextMode, takeover);
      if (!next.session_id || !next.device_id) {
        throw new Error($t("presence.sessionMissing"));
      }
      const deviceId = next.device_id;
      setActiveSession(deviceId, next.session_id, next, next.mode ?? nextMode);
      replaceDocumentPath(embedded ? sessionEmbedPath(next.session_id) : sessionPath(next.session_id), window.location.search);
      loading = false;
      ready = true;
      blocked = null;
      openSessionEvents(next.session_id);
    } catch (e) {
      handleLegacyError(e, nextMode);
    } finally {
      pending = false;
    }
  }

  function initialize() {
    loading = true;
    if (isSessionId(routeId)) {
      sessionId = routeId;
      openSessionEvents(routeId);
      return;
    }
    void acquireLegacy(requestedMode, false);
  }

  function reopenLegacy() {
    const deviceId = ended?.deviceId ?? resolvedDeviceId;
    if (deviceId) {
      window.location.href = `${legacyPath(deviceId)}${window.location.search}`;
    } else {
      window.location.href = "/";
    }
  }

  onMount(() => {
    void identityStore.ensure();
    initialize();
  });

  onDestroy(() => {
    unmounted = true;
    stopEvents();
    if (sessionId) deviceSessions.removeBySession(sessionId);
    if (resolvedDeviceId) deviceSessions.removeByDevice(resolvedDeviceId);
  });

</script>

<div class="flex min-h-0 flex-1 flex-col">
  {#if ended}
    <div class="flex w-full items-center justify-center p-6">
      <Card.Root class="w-full max-w-md">
        <Card.Header>
          <Card.Title>{$t(ended.invalid ? "presence.sessionInvalidTitle" : "presence.sessionEndedTitle")}</Card.Title>
          <Card.Description>
            {#if ended.invalid}
              {$t("presence.sessionInvalidDesc")}
            {:else}
              {sessionReasonMessage({ type: "session_ended", reason: ended.reason })}
            {/if}
          </Card.Description>
        </Card.Header>
        <Card.Footer class="flex flex-wrap justify-end gap-2">
          {#if !embedded}
            <Button variant="outline" onclick={() => (window.location.href = "/")}>{$t("presence.cancel")}</Button>
          {/if}
          {#if ended.deviceId}
            <Button onclick={reopenLegacy}>{$t("presence.reopenDevice")}</Button>
          {/if}
        </Card.Footer>
      </Card.Root>
    </div>
  {:else if unavailable}
    <div class="flex w-full items-center justify-center p-6">
      <Card.Root class="w-full max-w-md">
        <Card.Header>
          <Card.Title>{$t("presence.unavailableTitle")}</Card.Title>
          <Card.Description>{unavailable}</Card.Description>
        </Card.Header>
        <Card.Footer class="flex justify-end gap-2">
          {#if !embedded}
            <Button variant="outline" onclick={() => (window.location.href = "/")}>{$t("presence.cancel")}</Button>
          {/if}
        </Card.Footer>
      </Card.Root>
    </div>
  {:else if ready && mode === "readonly" && !embedded}
    <div
      class="flex shrink-0 flex-wrap items-center gap-2 border-b border-amber-200 bg-amber-50 px-4 py-2 text-sm text-amber-900 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
      <Eye class="size-4" />
      <span class="font-medium">{$t("presence.readOnly")}</span>
      <span class="text-amber-800/80 dark:text-amber-200/70">{$t("presence.readOnlyDesc")}</span>
      <div class="ml-auto flex items-center gap-2">
        {#if occupancy?.occupants?.length}
          <AvatarStack occupants={occupancy.occupants} {mineId} size={20} max={3} />
        {/if}
        {#if canRequestControl}
          <Button size="sm" variant="outline" onclick={requestControl} disabled={pending}>
            <Lock class="size-4 mr-1" />
            {$t(occupancy?.in_use ? "presence.takeover" : "presence.requestControl")}
          </Button>
        {/if}
      </div>
    </div>
  {/if}

  <div class="flex min-h-0 flex-1">
    {#if ended || unavailable}
      <!-- ended/unavailable cards are rendered above -->
    {:else if !ready && loading && !blocked && !error}
      <div class="flex w-full flex-col items-center justify-center gap-3">
        <Spinner class="size-8" />
        <span class="text-sm text-muted-foreground">{$t("presence.acquiring")}</span>
      </div>
    {:else if !ready && blocked}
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
          </Card.Content>
          <Card.Footer class="flex flex-wrap justify-end gap-2">
            {#if !embedded}
              <Button variant="outline" onclick={() => (window.location.href = "/")}>{$t("presence.cancel")}</Button>
            {/if}
            {#if blocked.can_observe && !embedded}
              <Button variant="secondary" onclick={() => acquireLegacy("readonly", false)} disabled={pending}>
                <Eye class="size-4 mr-1" />
                {$t("presence.observeOnly")}
              </Button>
            {/if}
            {#if blocked.can_takeover && allowTakeover}
              <Button onclick={() => acquireLegacy("control", true)} disabled={pending}>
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
              <Button variant="outline" onclick={() => (window.location.href = "/")}>{$t("presence.cancel")}</Button>
            {/if}
            <Button onclick={initialize} disabled={pending}>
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
    {:else if occupancy && resolvedDeviceId && sessionId}
      {@render children({ deviceId: resolvedDeviceId, sessionId, mode, occupancy })}
    {:else}
      <div class="flex w-full flex-col items-center justify-center gap-3">
        <Spinner class="size-8" />
        <span class="text-sm text-muted-foreground">{$t("presence.acquiring")}</span>
      </div>
    {/if}
  </div>
</div>
