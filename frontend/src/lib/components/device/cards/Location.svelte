<script lang="ts">
  import { clearDeviceLocation, setDeviceLocation } from "$lib/api/api";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import { parseLocationCoordinate } from "../location-support";
  import { t } from "svelte-i18n";

  const { deviceId, platform = "", ...restProps } = $props();

  let latitude = $state<string | number>("");
  let longitude = $state<string | number>("");
  let loading = $state(false);
  let error = $state("");
  let status = $state("");

  // Android emulators accept `adb emu geo fix` but have no command to clear it.
  const canClear = $derived(platform !== "android");

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  async function applyLocation() {
    if (!deviceId) return;
    error = "";
    status = "";
    const lat = parseLocationCoordinate(latitude, -90, 90);
    const lon = parseLocationCoordinate(longitude, -180, 180);
    if (lat === null || lon === null) {
      error = $t("device.location.invalidCoordinate");
      return;
    }
    loading = true;
    try {
      await setDeviceLocation(deviceId, { latitude: lat, longitude: lon });
      status = $t("device.location.setSuccess");
    } catch (err) {
      error = $t("device.location.setFailed", { values: { error: errorMessage(err) } });
    } finally {
      loading = false;
    }
  }

  async function clearLocation() {
    if (!deviceId) return;
    error = "";
    status = "";
    loading = true;
    try {
      await clearDeviceLocation(deviceId);
      status = $t("device.location.clearSuccess");
    } catch (err) {
      error = $t("device.location.clearFailed", { values: { error: errorMessage(err) } });
    } finally {
      loading = false;
    }
  }
</script>

<Card.Root {...restProps}>
  <Card.Header>
    <Card.Title>{$t("device.location.title")}</Card.Title>
    <Card.Description>{$t("device.location.description")}</Card.Description>
  </Card.Header>
  <Card.Content class="flex flex-col gap-2">
    <div class="grid grid-cols-2 gap-2">
      <div class="flex flex-col gap-1">
        <label class="text-xs text-muted-foreground" for="device-location-latitude">
          {$t("device.location.latitude")}
        </label>
        <Input
          id="device-location-latitude"
          type="number"
          step="any"
          min="-90"
          max="90"
          inputmode="decimal"
          placeholder="31.2304"
          bind:value={latitude}
          disabled={loading} />
      </div>
      <div class="flex flex-col gap-1">
        <label class="text-xs text-muted-foreground" for="device-location-longitude">
          {$t("device.location.longitude")}
        </label>
        <Input
          id="device-location-longitude"
          type="number"
          step="any"
          min="-180"
          max="180"
          inputmode="decimal"
          placeholder="121.4737"
          bind:value={longitude}
          disabled={loading} />
      </div>
    </div>
    <div class="flex flex-wrap gap-2">
      <Button onclick={applyLocation} disabled={loading || !deviceId}>
        {$t("device.location.set")}
      </Button>
      {#if canClear}
        <Button onclick={clearLocation} disabled={loading || !deviceId} variant="outline">
          {$t("device.location.clear")}
        </Button>
      {/if}
    </div>
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if status}
      <p class="text-sm text-muted-foreground">{status}</p>
    {/if}
  </Card.Content>
</Card.Root>
