<script lang="ts">
  import { onDestroy } from "svelte";
  import { t } from "svelte-i18n";
  import { RefreshCw } from "lucide-svelte";
  import { getDeviceConnect } from "$lib/api/api";
  import type { DeviceConnectInfo } from "$lib/api/schemas";
  import { connectCommand } from "./connect-support";
  import { deviceSessions } from "$lib/stores/device-sessions";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as InputGroup from "$lib/components/ui/input-group/index.js";
  import CopyButton from "$lib/components/ui/copy-button/copy-button.svelte";
  import { Spinner } from "$lib/components/ui/spinner/index.js";

  // `active` is the common tab being visible. The connect endpoint opens a
  // forwarding bridge on the server, so it is only requested once the user
  // opens the tab that shows it.
  const { deviceId, platform = "", active = false, ...restProps } = $props();

  let info = $state<DeviceConnectInfo | null>(null);
  let loading = $state(true);
  let error = $state("");
  let generation = 0;
  let requestedFor = "";

  const mode = $derived($deviceSessions.byDevice[deviceId]?.mode);
  const readOnly = $derived(mode === "readonly");
  const command = $derived(connectCommand(info));
  const description = $derived(
    platform === "ios" ? $t("device.connect.iosDescription") : $t("device.connect.description"),
  );

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  async function load() {
    if (!deviceId || readOnly) return;
    const current = ++generation;
    loading = true;
    error = "";
    try {
      const next = await getDeviceConnect(deviceId);
      if (current === generation) info = next;
    } catch (err) {
      if (current === generation) {
        info = null;
        error = $t("device.connect.failed", { values: { error: errorMessage(err) } });
      }
    } finally {
      if (current === generation) loading = false;
    }
  }

  $effect(() => {
    // A read-only session cannot open the adb endpoint, so do not turn its
    // expected 403 into a visible error.
    if (!active || readOnly || !deviceId || requestedFor === deviceId) return;
    requestedFor = deviceId;
    void load();
  });

  onDestroy(() => {
    generation++;
  });
</script>

<Card.Root {...restProps}>
  <Card.Header>
    <Card.Title>{$t("device.connect.title")}</Card.Title>
    <Card.Description>{description}</Card.Description>
    {#if !readOnly}
      <Card.Action>
        <Button
          variant="ghost"
          size="icon"
          class="size-7"
          title={$t("device.connect.refresh")}
          aria-label={$t("device.connect.refresh")}
          onclick={load}
          disabled={loading}>
          <RefreshCw class="size-4" />
        </Button>
      </Card.Action>
    {/if}
  </Card.Header>
  <Card.Content class="flex flex-col gap-2">
    {#if readOnly}
      <p class="text-sm text-muted-foreground">{$t("device.connect.readonly")}</p>
    {:else if loading}
      <div class="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner class="size-4" />
        {$t("device.connect.loading")}
      </div>
    {:else if error}
      <p class="text-sm text-destructive">{error}</p>
      <Button variant="secondary" class="self-start" onclick={load}>{$t("device.connect.retry")}</Button>
    {:else if command}
      <InputGroup.Root>
        <InputGroup.Input value={command} readonly class="font-mono" />
        <InputGroup.Addon align="inline-end">
          <CopyButton text={command} variant="ghost" size="icon" class="size-6" />
        </InputGroup.Addon>
      </InputGroup.Root>
    {/if}
  </Card.Content>
</Card.Root>
