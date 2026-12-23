<script lang="ts">
  import { page } from "$app/state";
  import { Button } from "$lib/components/ui/button/index.js";
  import { onMount } from "svelte";
  import * as NavigationMenu from "$lib/components/ui/navigation-menu/index.js";
  import * as Resizable from "$lib/components/ui/resizable/index.js";
  import * as Tooltip from "$lib/components/ui/tooltip/index.js";
  import { ArrowLeft, Columns2, Rows2 } from "lucide-svelte";
  import CardsContainer from "$lib/components/device/containers/CardsContainer.svelte";
  import { CopyButton } from "$lib/components/ui/copy-button";
  import { deviceStore } from "$lib/stores/device.svelte.js";
  import { layoutStore, toggleLayout } from "$lib/stores/layout.svelte";
  import { t } from "svelte-i18n";
  import GithubButton from "$lib/components/ui/github-button/github-button.svelte";
  import LanguageSwitcher from "$lib/components/ui/language-switcher/language-switcher.svelte";
  import ThemeToggle from "$lib/components/ui/theme-toggle/theme-toggle.svelte";
  import UpdateButton from "$lib/components/ui/update-button/update-button.svelte";
  import DeviceRemark from "$lib/components/device/DeviceRemark.svelte";
  import DeviceIosSettings from "$lib/components/device/DeviceIosSettings.svelte";
  import DeviceEmbedDialog from "$lib/components/device/DeviceEmbedDialog.svelte";
  import type { DeviceMeta } from "$lib/api/schemas.js";
  import ScreenAndroid from "$lib/components/scrcpy/screen-android.svelte";
  import ScreenIos from "$lib/components/scrcpy/screen-ios.svelte";
  import ScreenHarmony from "$lib/components/scrcpy/screen-harmony.svelte";
  import ScreenMyT from "$lib/components/scrcpy/screen-myt.svelte";
  import ScreenDemo from "$lib/components/scrcpy/screen-demo.svelte";
  import * as Alert from "$lib/components/ui/alert/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import { ScreenMode, setScreenMode } from "$lib/stores/screen-mode.svelte";
  import DeviceGuard from "$lib/components/device/DeviceGuard.svelte";
  import PresenceBadge from "$lib/components/device/PresenceBadge.svelte";
  import { identityStore } from "$lib/stores/identity.svelte";
  import UserMenu from "$lib/components/UserMenu.svelte";
  import type { DeviceAccessMode, Occupancy } from "$lib/api/schemas.js";
  import { deviceType } from "$lib/utils/device-type";

  const routeId = page.params.id as string;
  const title = page.url.searchParams.get("title") ?? routeId;
  // Legacy device-ID addresses request control by default; ?mode=readonly opts out.
  const requestedMode: DeviceAccessMode = page.url.searchParams.get("mode") === "readonly" ? "readonly" : "control";

  const device = $derived(deviceStore.deviceInfo);
  const deviceKind = $derived(
    device ? deviceType(device.platform, device.props, device.id, device.device_type) : null,
  );
  const isVertical = $derived(layoutStore.value === "vertical");
  const isHorizontal = $derived(!isVertical);
  let presence = $state<Occupancy | null>(null);
  let resolvedDeviceId = $state("");
  const readOnly = $derived(presence?.mode === "readonly" || presence?.state === "readonly");
  const mineId = $derived(identityStore.me?.id ?? "");

  function goBack() {
    // Full page navigation instead of SPA routing, and without replace() so
    // the device page stays in the browser history.
    window.location.href = "/";
  }

  function handleMetaSaved(id: string, meta: DeviceMeta) {
    if (deviceStore.deviceInfo?.id === id) {
      deviceStore.deviceInfo = { ...deviceStore.deviceInfo, meta };
    }
  }

  $effect(() => {
    if (!resolvedDeviceId) return;
    deviceStore.deviceId = resolvedDeviceId;
    void deviceStore.ensureDeviceInfo(resolvedDeviceId);
  });

  onMount(() => {
    globalThis.document.title = title;
    return () => {
      if (resolvedDeviceId) setScreenMode(resolvedDeviceId, ScreenMode.Control);
      deviceStore.clear();
      deviceStore.deviceInfo = null;
    };
  });
</script>

<div class="flex flex-col justify-center h-full">
  <DeviceGuard
    {routeId}
    {requestedMode}
    onstate={(next) => (presence = next)}
    onresolved={(id) => (resolvedDeviceId = id)}>
    {#snippet children({ deviceId })}
      <div class="flex min-h-0 flex-1 flex-col">
        <header class="shrink-0 flex items-center gap-2">
          <NavigationMenu.Root viewport={false} class="min-w-0 justify-start [&>div]:min-w-0">
            <NavigationMenu.List class="min-w-0 justify-start">
              <NavigationMenu.Item class="shrink-0">
                <NavigationMenu.Link>
                  <Button onclick={goBack} variant="secondary" size="icon" aria-label={$t("device.back")}>
                    <ArrowLeft />
                  </Button>
                </NavigationMenu.Link>
              </NavigationMenu.Item>
              <NavigationMenu.Item class="min-w-0">
                <div class="flex min-w-0 items-center gap-2 overflow-hidden">
                  {#if deviceKind === "myt"}
                    <span class="truncate max-sm:hidden">{$t("device.platform.myt")}</span>
                  {:else if device?.platform === "android"}
                    <span class="truncate max-sm:hidden"
                      >{$t("device.platform.android")}:{device?.props.model}
                      {$t("home.table.product")}:{device?.props.product}</span>
                  {:else if device?.platform === "ios"}
                    <span class="truncate max-sm:hidden">{$t("device.platform.ios")}</span>
                  {:else if device?.platform === "harmony"}
                    <span class="truncate max-sm:hidden"
                      >{$t("device.platform.harmony")}:{device?.props.model}
                      {$t("home.table.product")}:{device?.props.product}</span>
                  {:else if device?.platform === "demo"}
                    <span class="truncate max-sm:hidden"
                      >{$t("device.platform.demo")}:{device?.props.model}
                      {$t("home.table.product")}:{device?.props.product}</span>
                  {/if}
                  <span class="flex shrink-0 items-center whitespace-nowrap">
                    {device?.props.serial}
                    <CopyButton class="shrink-0" text={device?.props.serial ?? ""} />
                  </span>
                  <DeviceEmbedDialog {deviceId} />
                  <div class="shrink-0 max-sm:hidden">
                    <DeviceRemark {deviceId} meta={device?.meta} onsaved={handleMetaSaved} />
                  </div>
                  {#if presence}
                    <PresenceBadge occupancy={presence} {mineId} />
                  {/if}
                  {#if device?.platform === "ios"}
                    <div class="shrink-0">
                      <DeviceIosSettings {deviceId} meta={device?.meta} onsaved={handleMetaSaved} />
                    </div>
                  {/if}
                </div>
              </NavigationMenu.Item>
            </NavigationMenu.List>
          </NavigationMenu.Root>
          <div class="ml-auto pr-2 flex shrink-0 items-center gap-1">
            <UserMenu compact />
            <div class="hidden items-center gap-1 sm:flex">
              <UpdateButton />
              <LanguageSwitcher />
            </div>
            <Tooltip.Root>
              <Tooltip.Trigger>
                {#snippet child({ props })}
                  <Button
                    {...props}
                    onclick={toggleLayout}
                    variant="ghost"
                    size="icon"
                    aria-label={$t("device.layout.toggle")}>
                    {#if isHorizontal}
                      <Rows2 />
                    {:else}
                      <Columns2 />
                    {/if}
                  </Button>
                {/snippet}
              </Tooltip.Trigger>
              <Tooltip.Content side="bottom">
                <p>
                  {isHorizontal ? $t("device.layout.toVertical") : $t("device.layout.toHorizontal")}
                </p>
              </Tooltip.Content>
            </Tooltip.Root>
            <div class="hidden items-center gap-1 sm:flex">
              <ThemeToggle />
            </div>
            <GithubButton />
          </div>
        </header>
        <main class="flex-1 flex overflow-hidden border w-full h-full">
          {#if deviceStore.loading}
            <div class="flex flex-col items-center justify-center w-full gap-4">
              <Spinner class="size-8" />
              <span class="text-muted-foreground text-sm">连接中...</span>
            </div>
          {:else if deviceStore.error}
            <div class="p-4 w-full">
              <Alert.Root variant="destructive">
                <Alert.Title>获取设备信息失败</Alert.Title>
                <Alert.Description>{deviceStore.error}</Alert.Description>
              </Alert.Root>
            </div>
          {:else}
            <Resizable.PaneGroup direction={layoutStore.value}>
              <Resizable.Pane defaultSize={isHorizontal ? 30 : 40}>
                {#if deviceKind === "myt"}
                  <ScreenMyT {deviceId} control={!readOnly} class="h-full flex-1" />
                {:else if device?.platform === "android"}
                  <ScreenAndroid {deviceId} control={!readOnly} class="h-full flex-1" />
                {:else if device?.platform === "ios"}
                  <ScreenIos
                    {deviceId}
                    control={!readOnly}
                    streamTouch={device?.props.stream_touch === true}
                    vphone={deviceKind === "vphone"}
                    recents={device?.props.recents === true}
                    powerButton={device?.props.power_button === true}
                    class="h-full flex-1" />
                {:else if device?.platform === "harmony"}
                  <ScreenHarmony {deviceId} control={!readOnly} class="h-full flex-1" />
                {:else if device?.platform === "demo"}
                  <ScreenDemo {deviceId} control={!readOnly} class="h-full flex-1" />
                {/if}
              </Resizable.Pane>
              <Resizable.Handle withHandle />
              <Resizable.Pane>
                <div class="relative flex-1 px-2 pt-2 h-full">
                  {#if device?.platform}
                    <CardsContainer
                      {deviceId}
                      platform={device.platform}
                      deviceType={deviceKind ?? ""}
                      props={device.props ?? {}}
                      class="h-full" />
                  {/if}
                  {#if readOnly}
                    <div class="absolute inset-0 flex items-center justify-center bg-background/60">
                      <span
                        class="rounded-md bg-amber-100 px-3 py-1.5 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-200">
                        {$t("presence.readOnly")}
                      </span>
                    </div>
                  {/if}
                </div>
              </Resizable.Pane>
            </Resizable.PaneGroup>
          {/if}
        </main>
      </div>
    {/snippet}
  </DeviceGuard>
</div>
