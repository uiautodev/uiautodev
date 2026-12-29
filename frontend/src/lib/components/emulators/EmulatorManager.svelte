<script lang="ts">
  import { onDestroy } from "svelte";
  import { goto } from "$app/navigation";
  import { t } from "svelte-i18n";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import * as Select from "$lib/components/ui/select/index.js";
  import { Spinner } from "$lib/components/ui/spinner/index.js";
  import * as UnderlineTabs from "$lib/components/ui/underline-tabs/index.js";
  import {
    ExternalLink,
    Play,
    Plus,
    RefreshCw,
    RotateCcw,
    Settings2,
    Square,
    Trash2,
  } from "lucide-svelte";
  import {
    createEmulator,
    deleteEmulator,
    listEmulators,
    resetEmulator,
    startEmulator,
    stopEmulator,
  } from "$lib/api/api.js";
  import {
    EMULATOR_CREATE_PLATFORM_LIST,
    EMULATOR_PLATFORM_LIST,
    type Emulator,
    type EmulatorCreatePlatform,
    type EmulatorCreateRequest,
    type EmulatorList,
    type EmulatorOption,
    type EmulatorPlatform,
  } from "$lib/api/schemas.js";
  import { validateEmulatorName } from "$lib/utils/emulator";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let activePlatform = $state<EmulatorPlatform>("android");
  let list = $state<EmulatorList | null>(null);
  let loading = $state(false);
  let loadError = $state("");
  let busy = $state("");
  let pollTimer: ReturnType<typeof setInterval> | null = null;

  let createOpen = $state(false);
  let createNode = $state("");
  let createPlatform = $state<EmulatorCreatePlatform>("android");
  let createName = $state("");
  let createSystemImage = $state("");
  let createDeviceType = $state("");
  let createRuntime = $state("");
  let creating = $state(false);
  let createError = $state("");

  let deleteTarget = $state<Emulator | null>(null);
  let deleting = $state(false);
  let deleteError = $state("");

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function errorMessage(e: unknown): string {
    const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message;
    return message || (e instanceof Error ? e.message : $t("common.loadFailed"));
  }

  function optionsForNode(slaveID: string) {
    const node = (list?.nodes ?? []).find((node) => (node.slave_id ?? "") === slaveID);
    return node?.options ?? list?.options;
  }

  async function refresh(silent = false) {
    if (!token) return;
    if (!silent) loading = true;
    try {
      list = await listEmulators(token);
      loadError = "";
      // Reset the create target if that node disappeared (offline or removed).
      if (createNode && !(list.nodes ?? []).some((node) => (node.slave_id ?? "") === createNode)) {
        createNode = "";
      }
      // Keep the create-form defaults in sync with the freshly loaded options.
      const options = optionsForNode(createNode) ?? list.options;
      if (!createSystemImage) createSystemImage = options?.android_system_images[0] ?? "";
      if (!createDeviceType) createDeviceType = options?.ios_device_types[0]?.identifier ?? "";
      if (!createRuntime) createRuntime = options?.ios_runtimes[0]?.identifier ?? "";
    } catch (e) {
      if (isUnauthorized(e)) {
        onAuthExpired();
        return;
      }
      if (!silent) loadError = errorMessage(e);
    } finally {
      if (!silent) loading = false;
    }
  }

  // Running state changes in the background (emulator boot takes seconds), so
  // keep the list fresh while the page is open and visible.
  $effect(() => {
    if (!token) return;
    void refresh();
    pollTimer = setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      void refresh(true);
    }, 5000);
    return () => {
      if (pollTimer) clearInterval(pollTimer);
    };
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
  });

  const visibleEmulators = $derived(
    (list?.emulators ?? []).filter((emu) => emu.platform === activePlatform),
  );
  const platformCounts = $derived.by(() => {
    const counts: Record<EmulatorPlatform, number> = { android: 0, ios: 0, vphone: 0 };
    for (const emu of list?.emulators ?? []) counts[emu.platform]++;
    return counts;
  });
  const activeBudget = $derived(
    list
      ? activePlatform === "android"
        ? list.android.emu
        : activePlatform === "ios"
          ? list.ios.sim
          : list.ios.vphone
      : null,
  );
  const activeBudgetLabel = $derived(
    activePlatform === "android" ? "android.emu" : activePlatform === "ios" ? "ios.sim" : "ios.vphone",
  );
  const createNodeInfo = $derived(
    (list?.nodes ?? []).find((node) => (node.slave_id ?? "") === createNode),
  );
  const selectedOptions = $derived(createNodeInfo?.options ?? list?.options);
  const existingNames = $derived(
    (list?.emulators ?? [])
      .filter((emu) => emu.platform === createPlatform && (emu.slave_id ?? "") === createNode)
      .map((emu) => emu.name),
  );
  const nameError = $derived(
    createName.length > 0 ? validateEmulatorName(createPlatform, createName, existingNames) : null,
  );
  const createReady = $derived(
    createPlatform === "android"
      ? (createNodeInfo?.android_create_ready ?? list?.android_create_ready ?? false)
      : createPlatform === "ios"
        ? (createNodeInfo?.ios_ready ?? list?.ios_ready ?? false)
        : true,
  );

  function emulatorReady(emu: Emulator): boolean {
    if (emu.platform === "vphone") return true;
    const node = (list?.nodes ?? []).find(
      (node) => (node.slave_id ?? "") === (emu.slave_id ?? ""),
    );
    if (emu.platform === "android") {
      return node?.android_ready ?? list?.android_ready ?? false;
    }
    return node?.ios_ready ?? list?.ios_ready ?? false;
  }

  function selectCreateNode(value: string) {
    createNode = value === "local" ? "" : value;
    const options = optionsForNode(createNode) ?? list?.options;
    createSystemImage = options?.android_system_images[0] ?? "";
    createDeviceType = options?.ios_device_types[0]?.identifier ?? "";
    createRuntime = options?.ios_runtimes[0]?.identifier ?? "";
  }

  function openCreate() {
    createNode = "";
    createPlatform = activePlatform;
    createName = "";
    createError = "";
    const options = optionsForNode("") ?? list?.options;
    createSystemImage = options?.android_system_images[0] ?? "";
    createDeviceType = options?.ios_device_types[0]?.identifier ?? "";
    createRuntime = options?.ios_runtimes[0]?.identifier ?? "";
    createOpen = true;
  }

  function optionLabel(options: EmulatorOption[] | undefined, identifier: string): string {
    if (!identifier) return "";
    return options?.find((option) => option.identifier === identifier)?.name ?? identifier;
  }

  async function handleCreate() {
    if (nameError || creating) return;
    creating = true;
    createError = "";
    try {
      const request: EmulatorCreateRequest = {
        platform: createPlatform,
        name: createName.trim(),
      };
      if (createNode) {
        request.slave_id = createNode;
      }
      if (createPlatform === "android") {
        request.system_image = createSystemImage;
      } else if (createPlatform === "ios") {
        request.device = createDeviceType;
        request.runtime = createRuntime;
      }
      await createEmulator(token, request);
      activePlatform = createPlatform;
      createOpen = false;
      await refresh(true);
    } catch (e) {
      if (isUnauthorized(e)) {
        onAuthExpired();
        return;
      }
      createError = errorMessage(e);
    } finally {
      creating = false;
    }
  }

  async function runAction(key: string, action: () => Promise<unknown>) {
    busy = key;
    try {
      await action();
      await refresh(true);
    } catch (e) {
      if (isUnauthorized(e)) {
        onAuthExpired();
        return;
      }
      loadError = errorMessage(e);
    } finally {
      busy = "";
    }
  }

  function startDevice(emu: Emulator) {
    return runAction(`start:${emu.id}`, () => startEmulator(token, emu.id));
  }

  function stopDevice(emu: Emulator) {
    return runAction(`stop:${emu.id}`, () => stopEmulator(token, emu.id));
  }

  function resetDevice(emu: Emulator) {
    return runAction(`reset:${emu.id}`, () => resetEmulator(token, emu.id));
  }

  function openDevice(emu: Emulator) {
    if (!emu.running || !emu.device_id) return;
    void goto(`/device/${encodeURIComponent(emu.device_id)}`);
  }

  async function handleDelete() {
    if (!deleteTarget || deleting) return;
    deleting = true;
    deleteError = "";
    try {
      await deleteEmulator(token, deleteTarget.id);
      deleteTarget = null;
      await refresh(true);
    } catch (e) {
      if (isUnauthorized(e)) {
        onAuthExpired();
        return;
      }
      deleteError = errorMessage(e);
    } finally {
      deleting = false;
    }
  }

  const platformChip: Record<EmulatorPlatform, string> = {
    android: "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-400",
    ios: "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-400",
    vphone: "border-fuchsia-500/30 bg-fuchsia-500/10 text-fuchsia-700 dark:text-fuchsia-300",
  };

  function details(emu: Emulator): string {
    const parts = [emu.device, emu.system_image, emu.runtime].filter((part) => Boolean(part));
    if (emu.cpu_cores) parts.push(`${emu.cpu_cores}C`);
    if (emu.memory_mb) parts.push(`${emu.memory_mb} MB`);
    return parts.join(" · ");
  }
</script>

{#snippet stateChip(emu: Emulator)}
  <span
    class="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium {emu.running
      ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
      : 'border-border bg-muted text-muted-foreground'}">
    {$t(emu.running ? "emulators.state.running" : "emulators.state.stopped")}
  </span>
{/snippet}

<div class="flex flex-col gap-4">
  <div class="flex flex-wrap items-start justify-between gap-2">
    <div class="min-w-0">
      <h2 class="text-lg font-semibold text-foreground">{$t("emulators.title")}</h2>
      <p class="text-sm text-muted-foreground">{$t("emulators.desc")}</p>
      {#if activeBudget}
        <p class="mt-0.5 text-xs text-muted-foreground">
          {$t("emulators.capacity", {
            values: {
              platform: activeBudgetLabel,
              usage: activeBudget.usage,
              capacity: activeBudget.capacity,
            },
          })}
        </p>
      {/if}
    </div>
    <div class="flex shrink-0 items-center gap-2">
      <Button variant="outline" size="icon" onclick={() => refresh()} disabled={loading} aria-label={$t("common.refresh")} title={$t("common.refresh")}>
        <RefreshCw class={loading ? "animate-spin" : ""} />
      </Button>
      <Button onclick={openCreate}>
        <Plus />
        {$t("emulators.create.submit")}
      </Button>
    </div>
  </div>

  <UnderlineTabs.Root bind:value={activePlatform}>
    <UnderlineTabs.List>
      {#each EMULATOR_PLATFORM_LIST as platform (platform)}
        <UnderlineTabs.Trigger value={platform}>
          {$t(`emulators.platform.${platform}`)} ({platformCounts[platform]})
        </UnderlineTabs.Trigger>
      {/each}
    </UnderlineTabs.List>
  </UnderlineTabs.Root>

  {#if loadError}
    <p class="text-sm text-destructive">{loadError}</p>
  {/if}

  {#if activePlatform === "android" && list?.android_error}
    <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
      <span class="min-w-0 flex-1">{list.android_error}</span>
      <Button variant="outline" size="sm" onclick={() => goto("/config#emulator")}>
        <Settings2 />
        {$t("emulators.openSettings")}
      </Button>
    </div>
  {/if}
  {#if activePlatform === "ios" && list?.ios_error}
    <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
      <span class="min-w-0 flex-1">{list.ios_error}</span>
      <Button variant="outline" size="sm" onclick={() => goto("/config#emulator")}>
        <Settings2 />
        {$t("emulators.openSettings")}
      </Button>
    </div>
  {/if}
  {#if activePlatform === "vphone" && list?.vphone_error}
    <div class="rounded-md border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
      {list.vphone_error}
    </div>
  {/if}

  {#if !list || (loading && list.emulators.length === 0)}
    <Card.Root class="p-6">
      <p class="text-sm text-muted-foreground">{$t("common.loading")}</p>
    </Card.Root>
  {:else if visibleEmulators.length === 0}
    <Card.Root class="p-6">
      <p class="text-sm text-muted-foreground">
        {$t(activePlatform === "vphone" ? "emulators.vphone.empty" : "emulators.empty")}
      </p>
    </Card.Root>
  {:else}
    <div class="grid gap-3">
      {#each visibleEmulators as emu (emu.id)}
        <div class="flex flex-col gap-3 rounded-lg border border-border bg-card p-3 sm:flex-row sm:items-center">
          <div class="min-w-0 flex-1 space-y-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="truncate text-sm font-medium text-foreground">{emu.name}</span>
              <span class="rounded-full border px-2 py-0.5 text-xs font-medium {platformChip[emu.platform]}">
                {$t(`emulators.platform.${emu.platform}`)}
              </span>
              {@render stateChip(emu)}
              {#if emu.remote}
                <span
                  class="rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300"
                  title={emu.slave_id}>
                  {emu.slave_name || emu.slave_id}
                </span>
              {/if}
            </div>
            <p class="truncate text-xs text-muted-foreground">
              {emu.id}{details(emu) ? ` · ${details(emu)}` : ""}
            </p>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-1">
            {#if emu.running}
              <Button
                variant="outline"
                size="sm"
                disabled={busy === `stop:${emu.id}`}
                onclick={() => stopDevice(emu)}
                title={$t("emulators.actions.stop")}>
                {#if busy === `stop:${emu.id}`}<Spinner />{:else}<Square />{/if}
                <span class="hidden md:inline">{$t("emulators.actions.stop")}</span>
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={!emu.device_id}
                onclick={() => openDevice(emu)}
                title={emu.device_id ? $t("emulators.actions.open") : $t("emulators.actions.openDisabled")}>
                <ExternalLink />
                <span class="hidden md:inline">{$t("emulators.actions.open")}</span>
              </Button>
            {:else}
              <Button
                variant="outline"
                size="sm"
                disabled={busy === `start:${emu.id}` || !emulatorReady(emu)}
                onclick={() => startDevice(emu)}
                title={$t("emulators.actions.start")}>
                {#if busy === `start:${emu.id}`}<Spinner />{:else}<Play />{/if}
                <span class="hidden md:inline">{$t("emulators.actions.start")}</span>
              </Button>
            {/if}
            <Button
              variant="outline"
              size="sm"
              disabled={busy === `reset:${emu.id}`}
              onclick={() => resetDevice(emu)}
              title={
                emu.platform === "android"
                  ? $t("emulators.actions.resetTip")
                  : emu.platform === "ios"
                    ? $t("emulators.actions.resetIosTip")
                    : $t("emulators.actions.resetVphoneTip")
              }>
              {#if busy === `reset:${emu.id}`}<Spinner />{:else}<RotateCcw />{/if}
              <span class="hidden md:inline">{$t("emulators.actions.reset")}</span>
            </Button>
            <Button
              variant="ghost"
              size="icon"
              class="text-destructive hover:text-destructive"
              onclick={() => {
                deleteTarget = emu;
                deleteError = "";
              }}
              aria-label={$t("emulators.actions.delete")}
              title={$t("emulators.actions.delete")}>
              <Trash2 />
            </Button>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<Dialog.Root bind:open={createOpen}>
  <Dialog.Content class="sm:max-w-lg">
    <Dialog.Header>
      <Dialog.Title>{$t("emulators.create.title")}</Dialog.Title>
      <Dialog.Description>{$t("emulators.create.desc")}</Dialog.Description>
    </Dialog.Header>
    <div class="space-y-4">
      {#if (list?.nodes?.length ?? 0) > 1}
        <div class="space-y-1">
          <label for="emulator-node" class="text-sm font-medium text-foreground">{$t("emulators.create.nodeLabel")}</label>
          <Select.Root
            type="single"
            value={createNode || "local"}
            onValueChange={(value) => selectCreateNode(value)}>
            <Select.Trigger id="emulator-node" class="w-full">
              {createNode ? (createNodeInfo?.name || createNode) : $t("emulators.localNode")}
            </Select.Trigger>
            <Select.Content>
              {#each list?.nodes ?? [] as node (node.slave_id ?? "local")}
                <Select.Item value={node.slave_id || "local"}>
                  {node.slave_id ? (node.name || node.slave_id) : $t("emulators.localNode")}
                </Select.Item>
              {/each}
            </Select.Content>
          </Select.Root>
        </div>
      {/if}
      <div class="space-y-2">
        <p class="text-sm font-medium text-foreground">{$t("emulators.create.platformLabel")}</p>
        <div class="grid grid-cols-2 gap-2">
          {#each EMULATOR_CREATE_PLATFORM_LIST as platform (platform)}
            <button
              type="button"
              aria-pressed={createPlatform === platform}
              onclick={() => {
                createPlatform = platform;
                if (platform === "android") {
                  createSystemImage = selectedOptions?.android_system_images[0] ?? "";
                } else if (platform === "ios") {
                  createDeviceType = selectedOptions?.ios_device_types[0]?.identifier ?? "";
                  createRuntime = selectedOptions?.ios_runtimes[0]?.identifier ?? "";
                }
              }}
              class="rounded-md border px-3 py-2 text-start text-sm transition-colors {createPlatform === platform
                ? 'border-primary bg-primary/10 text-foreground'
                : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground'}">
              {$t(`emulators.platform.${platform}`)}
            </button>
          {/each}
        </div>
      </div>

      <div class="space-y-1">
        <label for="emulator-name" class="text-sm font-medium text-foreground">{$t("emulators.create.nameLabel")}</label>
        <Input
          id="emulator-name"
          type="text"
          bind:value={createName}
          placeholder={$t("emulators.create.namePlaceholder")}
          spellcheck="false"
          autocomplete="off" />
        {#if nameError}
          <p class="text-xs text-destructive">{$t(nameError)}</p>
        {:else}
          <p class="text-xs text-muted-foreground">{$t("emulators.create.nameHint")}</p>
        {/if}
      </div>

      {#if createPlatform === "android"}
        <div class="space-y-1">
          <label for="emulator-system-image" class="text-sm font-medium text-foreground"
            >{$t("emulators.create.systemImageLabel")}</label>
          {#if (selectedOptions?.android_system_images.length ?? 0) > 0}
            <Select.Root type="single" value={createSystemImage} onValueChange={(value) => (createSystemImage = value)}>
              <Select.Trigger id="emulator-system-image" class="w-full font-mono text-xs">
                {createSystemImage || $t("emulators.create.systemImageLabel")}
              </Select.Trigger>
              <Select.Content>
                {#each selectedOptions?.android_system_images ?? [] as image (image)}
                  <Select.Item value={image}>{image}</Select.Item>
                {/each}
              </Select.Content>
            </Select.Root>
          {:else}
            <Input
              id="emulator-system-image"
              type="text"
              bind:value={createSystemImage}
              placeholder="system-images;android-34;google_apis;arm64-v8a"
              spellcheck="false"
              autocomplete="off"
              class="font-mono text-xs" />
          {/if}
          {#if !createReady}
            <p class="text-xs text-amber-600 dark:text-amber-400">{$t("emulators.create.androidNotReady")}</p>
          {/if}
        </div>
      {:else if createPlatform === "ios"}
        <div class="space-y-1">
          <label for="emulator-device-type" class="text-sm font-medium text-foreground">{$t("emulators.create.deviceTypeLabel")}</label>
          <Select.Root type="single" value={createDeviceType} onValueChange={(value) => (createDeviceType = value)}>
            <Select.Trigger id="emulator-device-type" class="w-full">
              {optionLabel(selectedOptions?.ios_device_types, createDeviceType) || $t("emulators.create.deviceTypeLabel")}
            </Select.Trigger>
            <Select.Content>
              {#each selectedOptions?.ios_device_types ?? [] as option (option.identifier)}
                <Select.Item value={option.identifier}>{option.name}</Select.Item>
              {/each}
            </Select.Content>
          </Select.Root>
        </div>
        <div class="space-y-1">
          <label for="emulator-runtime" class="text-sm font-medium text-foreground">{$t("emulators.create.runtimeLabel")}</label>
          <Select.Root type="single" value={createRuntime} onValueChange={(value) => (createRuntime = value)}>
            <Select.Trigger id="emulator-runtime" class="w-full">
              {optionLabel(selectedOptions?.ios_runtimes, createRuntime) || $t("emulators.create.runtimeLabel")}
            </Select.Trigger>
            <Select.Content>
              {#each selectedOptions?.ios_runtimes ?? [] as option (option.identifier)}
                <Select.Item value={option.identifier}>{option.name}</Select.Item>
              {/each}
            </Select.Content>
          </Select.Root>
          {#if !createReady}
            <p class="text-xs text-amber-600 dark:text-amber-400">{$t("emulators.create.iosNotReady")}</p>
          {/if}
        </div>
      {:else}
        <p class="text-xs text-muted-foreground">{$t("emulators.create.vphoneHint")}</p>
      {/if}

      {#if createError}
        <p class="text-sm text-destructive">{createError}</p>
      {/if}
    </div>
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button {...props} variant="outline" size="sm">{$t("common.cancel")}</Button>
        {/snippet}
      </Dialog.Close>
      <Button size="sm" onclick={handleCreate} disabled={creating || Boolean(nameError) || !createName.trim()}>
        {#if creating}<Spinner />{/if}
        {$t("emulators.create.submit")}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root open={deleteTarget !== null} onOpenChange={(open) => (deleteTarget = open ? deleteTarget : null)}>
  <Dialog.Content class="sm:max-w-md">
    <Dialog.Header>
      <Dialog.Title>{$t("emulators.delete.title")}</Dialog.Title>
      <Dialog.Description>
        {$t("emulators.delete.desc", { values: { name: deleteTarget?.name ?? "" } })}
      </Dialog.Description>
    </Dialog.Header>
    {#if deleteError}
      <p class="text-sm text-destructive">{deleteError}</p>
    {/if}
    <Dialog.Footer>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button {...props} variant="outline" size="sm">{$t("common.cancel")}</Button>
        {/snippet}
      </Dialog.Close>
      <Button size="sm" variant="destructive" onclick={handleDelete} disabled={deleting}>
        {#if deleting}<Spinner />{/if}
        {$t("emulators.delete.confirm")}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
