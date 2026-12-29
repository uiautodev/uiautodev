<script lang="ts">
  import { RefreshCw, Trash2, Wifi } from "lucide-svelte";
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import { Spinner } from "$lib/components/ui/spinner/index.js";
  import { connectHarmonyWireless, disconnectHarmonyWireless, listHarmonyWirelessTargets } from "$lib/api/api.js";
  import type { HarmonyWirelessTarget } from "$lib/api/schemas.js";
  import { t } from "svelte-i18n";

  let { open = $bindable(false), onchanged }: { open?: boolean; onchanged?: () => void } = $props();

  let targets = $state<HarmonyWirelessTarget[]>([]);
  let address = $state("");
  let loading = $state(false);
  let connecting = $state(false);
  let removing = $state("");
  let error = $state("");
  let generation = 0;

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  async function load() {
    const current = ++generation;
    loading = true;
    error = "";
    try {
      const next = await listHarmonyWirelessTargets();
      if (current === generation) targets = next;
    } catch (err) {
      if (current === generation) {
        error = $t("home.harmonyWireless.loadFailed", { values: { error: errorMessage(err) } });
      }
    } finally {
      if (current === generation) loading = false;
    }
  }

  $effect(() => {
    if (!open) return;
    error = "";
    void load();
  });

  async function connect() {
    const value = address.trim();
    if (!value || connecting) return;
    connecting = true;
    error = "";
    try {
      await connectHarmonyWireless(value);
      address = "";
      await load();
      onchanged?.();
    } catch (err) {
      error = $t("home.harmonyWireless.connectFailed", { values: { error: errorMessage(err) } });
    } finally {
      connecting = false;
    }
  }

  async function disconnect(target: HarmonyWirelessTarget) {
    if (removing) return;
    removing = target.address;
    error = "";
    try {
      await disconnectHarmonyWireless(target.address);
      await load();
      onchanged?.();
    } catch (err) {
      error = $t("home.harmonyWireless.disconnectFailed", { values: { error: errorMessage(err) } });
    } finally {
      removing = "";
    }
  }
</script>

<Dialog.Root bind:open>
  <Dialog.Content class="sm:max-w-md">
    <Dialog.Header>
      <Dialog.Title class="flex items-center gap-2">
        <Wifi class="size-4" />
        {$t("home.harmonyWireless.title")}
      </Dialog.Title>
      <Dialog.Description>
        {$t("home.harmonyWireless.description")}
      </Dialog.Description>
    </Dialog.Header>

    <form
      class="flex gap-2"
      onsubmit={(e) => {
        e.preventDefault();
        void connect();
      }}>
      <Input
        bind:value={address}
        placeholder={$t("home.harmonyWireless.addressPlaceholder")}
        aria-label={$t("home.harmonyWireless.addressPlaceholder")}
        autocomplete="off"
        spellcheck="false"
        disabled={connecting} />
      <Button type="submit" disabled={connecting || !address.trim()}>
        {connecting ? $t("home.harmonyWireless.connecting") : $t("home.harmonyWireless.connect")}
      </Button>
    </form>

    {#if error}
      <p class="text-sm text-destructive" role="alert">{error}</p>
    {/if}

    <div class="space-y-2">
      <div class="flex items-center justify-between">
        <p class="text-xs font-medium text-muted-foreground">{$t("home.harmonyWireless.saved")}</p>
        <Button
          variant="ghost"
          size="icon"
          class="size-7"
          title={$t("common.refresh")}
          aria-label={$t("common.refresh")}
          onclick={load}
          disabled={loading}>
          <RefreshCw class="size-4" />
        </Button>
      </div>

      {#if loading && targets.length === 0}
        <div class="flex items-center gap-2 py-2 text-sm text-muted-foreground">
          <Spinner class="size-4" />
          {$t("home.loading")}
        </div>
      {:else if targets.length === 0}
        <p class="py-2 text-sm text-muted-foreground">{$t("home.harmonyWireless.empty")}</p>
      {:else}
        {#each targets as target (target.address)}
          <div class="flex items-center justify-between gap-2 rounded-md border border-border px-3 py-2">
            <div class="min-w-0">
              <p class="truncate font-mono text-xs text-foreground">{target.address}</p>
              <span class="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                <span class="size-1.5 rounded-full {target.connected ? 'bg-green-500' : 'bg-muted-foreground/50'}"></span>
                {target.connected
                  ? $t("home.harmonyWireless.connected")
                  : $t("home.harmonyWireless.disconnected")}
              </span>
            </div>
            <Button
              variant="ghost"
              size="sm"
              class="shrink-0 text-xs"
              onclick={() => disconnect(target)}
              disabled={removing === target.address}>
              <Trash2 class="size-3.5" />
              {removing === target.address
                ? $t("home.harmonyWireless.disconnecting")
                : $t("home.harmonyWireless.disconnect")}
            </Button>
          </div>
        {/each}
      {/if}
    </div>

    <Dialog.Footer>
      <Button variant="outline" onclick={() => (open = false)}>{$t("common.close")}</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
