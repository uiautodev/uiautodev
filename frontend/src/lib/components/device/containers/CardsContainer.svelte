<script lang="ts">
  import * as Tabs from "$lib/components/ui/tabs/index.js";
  import Separator from "../../ui/separator/separator.svelte";
  import AppInstall from "../cards/AppInstall.svelte";
  import DeviceConnect from "../cards/DeviceConnect.svelte";
  import CurrentApp from "../cards/CurrentApp.svelte";
  import Clipboard from "../cards/Clipboard.svelte";
  import Location from "../cards/Location.svelte";
  import Language from "../cards/Language.svelte";
  import AutoGLM from "../cards/AutoGLM.svelte";
  import Plugin from "../cards/Plugin.svelte";
  import PluginIframe from "../cards/PluginIframe.svelte";
  import { useLocalStorage } from "$lib/utils/localstorage.svelte";
  import { deviceStore } from "$lib/stores/device.svelte";
  import Inspect from "../cards/inspect/Inspect.svelte";
  import MCP from "$lib/components/mcp/MCP.svelte";
  import Terminal from "../cards/Terminal.svelte";
  import Files from "../cards/Files.svelte";
  import TabContent from "./TabContent.svelte";
  import { api } from "$lib/api/api.js";
  import type { Plugin as PluginData } from "$lib/api/schemas.js";
  import { t } from "svelte-i18n";
  import { onMount, type Component } from "svelte";
  import { scrollTabsOnWheel } from "$lib/utils/scroll-tabs";
  import { supportsDeviceLocation } from "../location-support";
  import { supportsDeviceLanguage } from "../language-support";
  import { supportsDeviceConnect } from "../cards/connect-support";
  import { cardsFor, type DeviceCardKey } from "../cards/cards-for";

  let { deviceId, platform, deviceType = "", props = {}, class: className = "", ...restProps } = $props();

  // The interactive terminal works on Android (adb shell v2), HarmonyOS (hdc
  // shell) and MYT devices, including remote cluster devices: the master
  // rewrites the global device ID to the slave-local ID before forwarding.
  const terminalEnabled = $derived(platform === "android" || platform === "harmony" || platform === "myt");
  const isMyT = $derived(deviceType === "myt" || platform === "myt");
  // MYT cloud phones report platform "android" now, but plugins still declare
  // platforms with the concrete type ("myt") so keep filtering by that.
  const pluginPlatform = $derived(isMyT ? "myt" : platform);

  // define cards here so page doesn't need to manage them
  // Cards have different props, so the map is intentionally loose; every card
  // accepts the shared device props at runtime.
  const CARD_COMPONENTS: Record<DeviceCardKey, Component<any>> = {
    deviceConnect: DeviceConnect,
    appInstall: AppInstall,
    currentApp: CurrentApp,
    clipboard: Clipboard,
    language: Language,
    location: Location,
  };

  const locationSupported = $derived(supportsDeviceLocation(platform, deviceId, props, deviceType));
  const languageSupported = $derived(supportsDeviceLanguage(platform, deviceId, props, deviceType));
  // vphone and iOS 27+ native control have no WDA/devicekit endpoint.
  const connectSupported = $derived(supportsDeviceConnect(platform, deviceType, props));
  const cards = $derived(
    cardsFor(platform, locationSupported, languageSupported).filter(
      (key) => key !== "deviceConnect" || connectSupported,
    ),
  );
  let tabValue = useLocalStorage("device-cards-tab", "inspect");
  let tabsList: HTMLElement | null = $state(null);

  // 从屏幕或元素树选中元素时，自动切换到 inspect 标签
  $effect(() => {
    if (deviceStore.nodeSelected) {
      tabValue.current = "inspect";
    }
  });

  function revealActiveTab(list: HTMLElement, value: string) {
    const active = [...list.querySelectorAll<HTMLElement>('[data-slot="tabs-trigger"]')].find(
      (tab) => tab.dataset.value === value,
    );
    if (!active) return;
    const listRect = list.getBoundingClientRect();
    const activeRect = active.getBoundingClientRect();
    if (activeRect.left < listRect.left) {
      list.scrollLeft -= listRect.left - activeRect.left;
    } else if (activeRect.right > listRect.right) {
      list.scrollLeft += activeRect.right - listRect.right;
    }
  }

  let allPlugins: PluginData[] = $state([]);
  let cardPlugins = $derived(allPlugins.filter((p) => p.manifest.display !== "tab"));
  let tabPlugins = $derived(allPlugins.filter((p) => p.manifest.display === "tab"));

  // A restored plugin tab can be outside the visible strip after reload.
  $effect(() => {
    const list = tabsList;
    const value = tabValue.current;
    if (!list || !value || (tabPlugins.length === 0 && value.startsWith("plugin-tab-"))) return;
    revealActiveTab(list, value);
  });

  async function loadPlugins() {
    const query = new URLSearchParams({ platform: pluginPlatform, enabled: "enabled" });
    const res = await api.get(`/api/v1/plugins?${query.toString()}`);
    allPlugins = res.data ?? [];
  }

  onMount(() => {
    loadPlugins().catch((e) => console.error("failed to load plugins", e));
  });
</script>

<div class="card-container {className}" {...restProps}>
  <Tabs.Root bind:value={tabValue.current} class="background-white h-full flex flex-col">
    <Tabs.List
      bind:ref={tabsList}
      class="device-tabs-scroll w-fit max-w-full justify-start overflow-x-auto overflow-y-hidden"
      onwheel={scrollTabsOnWheel}>
      <Tabs.Trigger value="common" class="w-30">{$t("device.tabs.common")}</Tabs.Trigger>
      <Tabs.Trigger value="inspect" class="w-30">{$t("device.tabs.inspect")}</Tabs.Trigger>
      <Tabs.Trigger disabled={!terminalEnabled} value="terminal" class="w-30"
        >{$t("device.tabs.terminal")}</Tabs.Trigger>
      {#if isMyT}
        <Tabs.Trigger value="files" class="w-30">{$t("device.tabs.files")}</Tabs.Trigger>
      {/if}
      <Tabs.Trigger value="mcp" class="w-30">{$t("device.tabs.mcp")}</Tabs.Trigger>
      <Tabs.Trigger value="plugin" class="w-30">{$t("device.tabs.plugin")}</Tabs.Trigger>
      {#each tabPlugins as plugin}
        <Tabs.Trigger value={"plugin-tab-" + plugin.id} class="relative">
          {plugin.manifest.name}
          <span
            class="absolute -top-1 -right-1 text-[8px] bg-emerald-100 text-emerald-700 px-1 rounded-full leading-none"
            >{$t("device.tabs.pluginBadge")}</span>
        </Tabs.Trigger>
      {/each}
    </Tabs.List>
    <Separator class="mb-2" />
    <TabContent value="plugin">
      <Plugin plugins={cardPlugins} />
    </TabContent>
    <TabContent value="common" class="common-cards">
      {#each cards as key (key)}
        {@const Card = CARD_COMPONENTS[key]}
        {#if key === "deviceConnect"}
          <Card {deviceId} {platform} active={tabValue.current === "common"} />
        {:else}
          <Card {deviceId} {platform} {deviceType} />
        {/if}
      {/each}
    </TabContent>
    <TabContent value="ai">
      <AutoGLM />
    </TabContent>
    <TabContent value="inspect">
      <Inspect />
    </TabContent>
    <TabContent value="terminal">
      <Terminal {deviceId} active={tabValue.current === "terminal"} class="h-full" />
    </TabContent>
    {#if isMyT}
      <TabContent value="files">
        <Files {deviceId} active={tabValue.current === "files"} class="h-full" />
      </TabContent>
    {/if}
    <TabContent value="mcp">
      <MCP />
    </TabContent>
    {#each tabPlugins as plugin}
      <TabContent value={"plugin-tab-" + plugin.id}>
        <PluginIframe {plugin} {deviceId} class="w-full h-full" />
      </TabContent>
    {/each}
  </Tabs.Root>
</div>

<style>
  .card-container {
    container-type: inline-size;
  }

  :global(.device-tabs-scroll) {
    -ms-overflow-style: none;
    scrollbar-width: none;
  }

  :global(.device-tabs-scroll::-webkit-scrollbar) {
    display: none;
  }

  :global(.common-cards) {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    align-content: start;
    align-items: start;
    gap: 0.5rem;
  }

  @container (width >= 640px) {
    :global(.common-cards) {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
</style>
