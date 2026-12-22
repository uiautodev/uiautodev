<script lang="ts">
  import { clearDeviceLocation, setDeviceLocation } from "$lib/api/api";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import {
    LOCATION_PRESETS,
    parseLocationCoordinate,
    supportsLocationClear,
    type LocationPreset,
  } from "../location-support";
  import { t } from "svelte-i18n";

  const { deviceId, platform = "", deviceType = "", ...restProps } = $props();

  let latitude = $state<string | number>("");
  let longitude = $state<string | number>("");
  let loading = $state(false);
  let error = $state("");
  let status = $state("");

  // Android emulators accept `adb emu geo fix` and MYT cloud phones expose a
  // set command, but neither platform has a command to clear the location.
  const canClear = $derived(supportsLocationClear(platform, deviceType));

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  async function applyCoordinates(lat: number, lon: number) {
    if (!deviceId) return;
    error = "";
    status = "";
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

  async function applyLocation() {
    const lat = parseLocationCoordinate(latitude, -90, 90);
    const lon = parseLocationCoordinate(longitude, -180, 180);
    if (lat === null || lon === null) {
      error = $t("device.location.invalidCoordinate");
      status = "";
      return;
    }
    await applyCoordinates(lat, lon);
  }

  async function applyPreset(preset: LocationPreset) {
    latitude = preset.latitude;
    longitude = preset.longitude;
    await applyCoordinates(preset.latitude, preset.longitude);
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
  <Card.Content class="flex flex-col gap-3">
    <div class="grid grid-cols-3 gap-2">
      {#each LOCATION_PRESETS as preset (preset.id)}
        <Button
          variant="outline"
          size="sm"
          class="w-full min-w-0 px-1 text-xs"
          onclick={() => applyPreset(preset)}
          disabled={loading || !deviceId}>
          {$t(preset.labelKey)}
        </Button>
      {/each}
    </div>
    <div class="flex items-end gap-2">
      <div class="flex min-w-0 flex-1 flex-col gap-1">
        <label class="whitespace-nowrap text-xs text-muted-foreground" for="device-location-latitude">
          {$t("device.location.latitude")}
        </label>
        <Input
          id="device-location-latitude"
          class="px-1.5 text-xs"
          type="number"
          step="any"
          min="-90"
          max="90"
          inputmode="decimal"
          placeholder="31.2304"
          bind:value={latitude}
          disabled={loading} />
      </div>
      <div class="flex min-w-0 flex-1 flex-col gap-1">
        <label class="whitespace-nowrap text-xs text-muted-foreground" for="device-location-longitude">
          {$t("device.location.longitude")}
        </label>
        <Input
          id="device-location-longitude"
          class="px-1.5 text-xs"
          type="number"
          step="any"
          min="-180"
          max="180"
          inputmode="decimal"
          placeholder="121.4737"
          bind:value={longitude}
          disabled={loading} />
      </div>
      <Button class="shrink-0 px-3" onclick={applyLocation} disabled={loading || !deviceId}>
        {$t("device.location.set")}
      </Button>
    </div>
    {#if canClear}
      <div class="flex">
        <Button onclick={clearLocation} disabled={loading || !deviceId} variant="outline" size="sm">
          {$t("device.location.clear")}
        </Button>
      </div>
    {/if}
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if status}
      <p class="text-sm text-muted-foreground">{status}</p>
    {/if}
  </Card.Content>
</Card.Root>
