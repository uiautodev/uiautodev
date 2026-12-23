<script lang="ts">
  import { onMount } from "svelte";
  import { AsyncButton } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import * as Select from "$lib/components/ui/select/index.js";
  import { Check, MonitorSmartphone, X } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import { getEmulatorConfig, setEmulatorConfig } from "$lib/api/api.js";
  import type { EmulatorConfig, EmulatorConfigView, EmulatorToolStatus } from "$lib/api/schemas.js";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let androidSDK = $state("");
  let androidEmulator = $state("");
  let androidAvdManager = $state("");
  let androidSystemImage = $state("");
  let iosSimctl = $state("");
  let status = $state<EmulatorToolStatus | null>(null);
  let systemImages = $state<string[]>([]);
  let loading = $state(true);
  let saving = $state(false);
  let saved = $state(false);
  let error = $state("");

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function applyConfig(view: EmulatorConfigView) {
    androidSDK = view.android_sdk ?? "";
    androidEmulator = view.android_emulator ?? "";
    androidAvdManager = view.android_avdmanager ?? "";
    androidSystemImage = view.android_system_image ?? "";
    iosSimctl = view.ios_simctl ?? "";
    status = view.status;
    systemImages = view.android_system_images ?? [];
  }

  async function load() {
    if (!token) return;
    loading = true;
    error = "";
    try {
      applyConfig(await getEmulatorConfig(token));
    } catch (e) {
      console.error("failed to load emulator config", e);
      error = e instanceof Error ? e.message : $t("common.loadFailed");
      if (isUnauthorized(e)) onAuthExpired();
    } finally {
      loading = false;
    }
  }

  async function save() {
    saving = true;
    error = "";
    try {
      const config: EmulatorConfig = {
        android_sdk: androidSDK.trim(),
        android_emulator: androidEmulator.trim(),
        android_avdmanager: androidAvdManager.trim(),
        android_system_image: androidSystemImage.trim(),
        ios_simctl: iosSimctl.trim(),
      };
      applyConfig(await setEmulatorConfig(token, config));
      saved = true;
    } catch (e) {
      console.error("failed to save emulator config", e);
      const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message;
      error = message || (e instanceof Error ? e.message : $t("common.saveFailed"));
      if (isUnauthorized(e)) onAuthExpired();
    } finally {
      saving = false;
    }
  }

  onMount(load);
</script>

{#snippet statusIcon(ok: boolean | undefined)}
  {#if ok}
    <Check class="size-4 text-emerald-600 dark:text-emerald-400" aria-label={$t("emulators.settings.available")} />
  {:else}
    <X class="size-4 text-destructive" aria-label={$t("emulators.settings.missing")} />
  {/if}
{/snippet}

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <MonitorSmartphone />
      {$t("emulators.settings.title")}
    </Card.Title>
    <Card.Description>{$t("emulators.settings.desc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-5">
    {#if loading}
      <p class="text-sm text-muted-foreground">{$t("common.loading")}</p>
    {:else}
      <section class="space-y-4">
        <h3 class="text-sm font-semibold text-foreground">{$t("emulators.platform.android")}</h3>
        <div class="space-y-1">
          <label for="android-sdk" class="flex items-center gap-2 text-sm font-medium text-foreground">
            {$t("emulators.settings.androidSDK")}
            {@render statusIcon(status?.android_sdk)}
          </label>
          <Input
            id="android-sdk"
            type="text"
            bind:value={androidSDK}
            disabled={saving}
            spellcheck="false"
            autocomplete="off"
            class="font-mono text-xs" />
          <p class="text-xs text-muted-foreground">{$t("emulators.settings.androidSDKHint")}</p>
        </div>
        <div class="space-y-1">
          <label for="android-emulator" class="flex items-center gap-2 text-sm font-medium text-foreground">
            {$t("emulators.settings.androidEmulator")}
            {@render statusIcon(status?.android_emulator)}
          </label>
          <Input
            id="android-emulator"
            type="text"
            bind:value={androidEmulator}
            disabled={saving}
            spellcheck="false"
            autocomplete="off"
            class="font-mono text-xs" />
          <p class="text-xs text-muted-foreground">{$t("emulators.settings.androidEmulatorHint")}</p>
        </div>
        <div class="space-y-1">
          <label for="android-avdmanager" class="flex items-center gap-2 text-sm font-medium text-foreground">
            {$t("emulators.settings.androidAvdManager")}
            {@render statusIcon(status?.android_avdmanager)}
          </label>
          <Input
            id="android-avdmanager"
            type="text"
            bind:value={androidAvdManager}
            disabled={saving}
            spellcheck="false"
            autocomplete="off"
            class="font-mono text-xs" />
          <p class="text-xs text-muted-foreground">{$t("emulators.settings.androidAvdManagerHint")}</p>
        </div>
        <div class="space-y-1">
          <label for="android-system-image" class="text-sm font-medium text-foreground"
            >{$t("emulators.settings.androidSystemImage")}</label>
          {#if systemImages.length > 0}
            <Select.Root type="single" value={androidSystemImage} onValueChange={(value) => (androidSystemImage = value)}>
              <Select.Trigger id="android-system-image" class="w-full font-mono text-xs">
                {androidSystemImage || $t("emulators.settings.pickSystemImage")}
              </Select.Trigger>
              <Select.Content>
                {#each systemImages as image (image)}
                  <Select.Item value={image}>{image}</Select.Item>
                {/each}
              </Select.Content>
            </Select.Root>
          {:else}
            <Input
              id="android-system-image"
              type="text"
              bind:value={androidSystemImage}
              disabled={saving}
              placeholder="system-images;android-34;google_apis;arm64-v8a"
              spellcheck="false"
              autocomplete="off"
              class="font-mono text-xs" />
          {/if}
          <p class="text-xs text-muted-foreground">{$t("emulators.settings.androidSystemImageHint")}</p>
        </div>
      </section>

      <section class="space-y-4 border-t border-border pt-4">
        <h3 class="text-sm font-semibold text-foreground">
          {$t("emulators.platform.ios")}
          {#if status && !status.ios_supported}
            <span class="ml-2 text-xs font-normal text-muted-foreground">{$t("emulators.settings.iosUnsupported")}</span>
          {/if}
        </h3>
        <div class="space-y-1">
          <label for="ios-simctl" class="flex items-center gap-2 text-sm font-medium text-foreground">
            {$t("emulators.settings.iosSimctl")}
            {@render statusIcon(status?.ios_simctl)}
          </label>
          <Input
            id="ios-simctl"
            type="text"
            bind:value={iosSimctl}
            disabled={saving}
            spellcheck="false"
            autocomplete="off"
            class="font-mono text-xs" />
          <p class="text-xs text-muted-foreground">{$t("emulators.settings.iosSimctlHint")}</p>
        </div>
      </section>
    {/if}

    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {/if}
    <AsyncButton
      onclick={save}
      disabled={saving || loading}
      loading={saving}
      bind:success={saved}
      loadingLabel={$t("common.saving")}
      successLabel={$t("common.saved")}>
      {$t("common.save")}
    </AsyncButton>
  </Card.Content>
</Card.Root>
