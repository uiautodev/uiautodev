<script lang="ts">
  import { onMount } from "svelte";
  import { AsyncButton } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import { Switch } from "$lib/components/ui/switch/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Cloud, Plus, Save, Trash2 } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import { getMYTConfig, setMYTConfig } from "$lib/api/api.js";
  import type { MYTConfig } from "$lib/api/schemas.js";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let hosts = $state<string[]>([""]);
  let autoDiscover = $state(false);
  let loading = $state(true);
  let saving = $state(false);
  let saved = $state(false);
  let error = $state("");

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function applyConfig(cfg: MYTConfig) {
    hosts = cfg.hosts?.length ? cfg.hosts.map((host) => host.ip) : [""];
    autoDiscover = cfg.auto_discover ?? false;
  }

  async function load() {
    if (!token) return;
    loading = true;
    error = "";
    try {
      applyConfig(await getMYTConfig(token));
    } catch (e) {
      console.error("failed to load myt config", e);
      error = e instanceof Error ? e.message : $t("common.loadFailed");
      if (isUnauthorized(e)) onAuthExpired();
    } finally {
      loading = false;
    }
  }

  function addHost() {
    hosts = [...hosts, ""];
  }

  function removeHost(index: number) {
    const next = hosts.filter((_, i) => i !== index);
    hosts = next.length ? next : [""];
  }

  async function save() {
    saving = true;
    error = "";
    try {
      const ips = hosts.map((ip) => ip.trim()).filter((ip) => ip.length > 0);
      const cfg: MYTConfig = {
        hosts: ips.map((ip) => ({ ip })),
        auto_discover: autoDiscover,
      };
      applyConfig(await setMYTConfig(token, cfg));
      saved = true;
    } catch (e) {
      console.error("failed to save myt config", e);
      const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message;
      error = message || (e instanceof Error ? e.message : $t("common.saveFailed"));
      if (isUnauthorized(e)) onAuthExpired();
    } finally {
      saving = false;
    }
  }

  onMount(load);
</script>

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <Cloud />
      {$t("myt.title")}
    </Card.Title>
    <Card.Description>{$t("myt.desc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    {#if loading}
      <p class="text-sm text-muted-foreground">{$t("common.loading")}</p>
    {:else}
      <div class="space-y-2">
        <div class="flex items-center justify-between gap-2">
          <span class="text-sm font-medium text-foreground">{$t("myt.hostsLabel")}</span>
          <Button size="sm" variant="outline" onclick={addHost} disabled={saving}>
            <Plus />
            {$t("myt.addHost")}
          </Button>
        </div>
        {#each hosts as _, index}
          <div class="flex items-center gap-2">
            <Input
              type="text"
              placeholder="192.168.10.200"
              bind:value={hosts[index]}
              disabled={saving}
              spellcheck="false"
              autocomplete="off"
              class="flex-1" />
            <Button
              size="icon"
              variant="ghost"
              onclick={() => removeHost(index)}
              disabled={saving}
              aria-label={$t("myt.removeHost")}
              title={$t("myt.removeHost")}>
              <Trash2 />
            </Button>
          </div>
        {/each}
        <p class="text-xs text-muted-foreground">{$t("myt.hostsHint")}</p>
      </div>

      <div class="flex items-center justify-between gap-4 rounded-md border border-border p-3">
        <div>
          <p class="text-sm font-medium text-foreground">{$t("myt.autoDiscoverLabel")}</p>
          <p class="text-xs text-muted-foreground">{$t("myt.autoDiscoverHint")}</p>
        </div>
        <Switch bind:checked={autoDiscover} disabled={saving} />
      </div>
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
      <Save />
      {$t("common.save")}
    </AsyncButton>
  </Card.Content>
</Card.Root>
