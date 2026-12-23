<script lang="ts">
  import { onMount, onDestroy } from "svelte";
  import { page } from "$app/state";
  import { t } from "svelte-i18n";
  import * as Alert from "$lib/components/ui/alert/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import DeviceGuard from "$lib/components/device/DeviceGuard.svelte";
  import ScreenAndroid from "$lib/components/scrcpy/screen-android.svelte";
  import ScreenIos from "$lib/components/scrcpy/screen-ios.svelte";
  import ScreenHarmony from "$lib/components/scrcpy/screen-harmony.svelte";
  import ScreenMyT from "$lib/components/scrcpy/screen-myt.svelte";
  import ScreenDemo from "$lib/components/scrcpy/screen-demo.svelte";
  import { deviceStore } from "$lib/stores/device.svelte";
  import type { DeviceAccessMode } from "$lib/api/schemas";
  import { deviceType } from "$lib/utils/device-type";

  const routeId = page.params.id as string;
  const requestedMode: DeviceAccessMode =
    page.url.searchParams.get("mode") === "readonly" ? "readonly" : "control";
  let resolvedDeviceId = $state("");

  const device = $derived(deviceStore.deviceInfo);
  const deviceKind = $derived(
    device ? deviceType(device.platform, device.props, device.id, device.device_type) : null,
  );

  $effect(() => {
    if (!resolvedDeviceId) return;
    deviceStore.deviceId = resolvedDeviceId;
    void deviceStore.ensureDeviceInfo(resolvedDeviceId);
  });

  onMount(() => {
    return () => {
      deviceStore.clear();
      deviceStore.deviceInfo = null;
    };
  });

  onDestroy(() => {
    deviceStore.clear();
    deviceStore.deviceInfo = null;
  });
</script>

<main class="flex h-full min-h-0 w-full flex-col bg-background text-foreground">
  <DeviceGuard
    {routeId}
    {requestedMode}
    embedded
    allowTakeover={requestedMode === "control"}
    onresolved={(id) => (resolvedDeviceId = id)}>
    {#snippet children({ deviceId, mode })}
      {#if deviceStore.loading}
        <div class="flex w-full flex-col items-center justify-center gap-3">
          <Spinner class="size-8" />
          <span class="text-sm text-muted-foreground">{$t("home.loading")}</span>
        </div>
      {:else if deviceStore.error}
        <div class="w-full p-4">
          <Alert.Root variant="destructive">
            <Alert.Title>{$t("embed.loadFailed")}</Alert.Title>
            <Alert.Description>{deviceStore.error}</Alert.Description>
          </Alert.Root>
        </div>
      {:else if device}
        <div class="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden">
          {#if deviceKind === "myt"}
            <ScreenMyT {deviceId} control={mode === "control"} showToolbar={false} showHeader={false} class="h-full w-full" />
          {:else if device.platform === "android"}
            <ScreenAndroid
              {deviceId}
              control={mode === "control"}
              maxFps={15}
              maxSize={1024}
              showToolbar={false}
              showHeader={false}
              class="h-full w-full" />
          {:else if device.platform === "ios"}
            <ScreenIos
              {deviceId}
              control={mode === "control"}
              streamTouch={device.props.stream_touch === true}
              vphone={deviceKind === "vphone"}
              recents={device.props.recents === true}
              powerButton={device.props.power_button === true}
              maxFps={15}
              maxSize={1024}
              showToolbar={false}
              showHeader={false}
              class="h-full w-full" />
          {:else if device.platform === "harmony"}
            <ScreenHarmony
              {deviceId}
              control={mode === "control"}
              maxFps={15}
              maxSize={1024}
              showToolbar={false}
              showHeader={false}
              class="h-full w-full" />
          {:else if device.platform === "demo"}
            <ScreenDemo
              {deviceId}
              control={mode === "control"}
              maxFps={15}
              maxSize={1024}
              showToolbar={false}
              showHeader={false}
              class="h-full w-full" />
          {/if}
        </div>
      {/if}
    {/snippet}
  </DeviceGuard>
</main>
