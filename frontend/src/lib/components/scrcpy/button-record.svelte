<script lang="ts">
  import ButtonTooltip from "./button-tooltip.svelte";
  import { CircleDot, Video } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import type { ScreenHandler } from "./types";
  import { screenRecording, toggleScreenRecording } from "$lib/stores/screen-control.svelte";

  interface Props {
    screenHandler: ScreenHandler;
    deviceId: string;
    // Two-column toolbars in a short pane use the smaller button that fits.
    compact?: boolean;
  }

  let { screenHandler, deviceId, compact = false }: Props = $props();

  let disabled = $derived(!screenHandler.startRecord || !screenHandler.stopRecord);
  let recording = $derived(!!screenRecording[deviceId]);

  async function handleClick() {
    if (disabled) return;
    await toggleScreenRecording(deviceId, screenHandler);
  }
</script>

<ButtonTooltip
  size="sm"
  variant="ghost"
  side="right"
  {disabled}
  class={[
    compact ? "size-7" : "size-8",
    "shrink-0 cursor-pointer rounded p-0 disabled:!pointer-events-auto",
    recording && "text-red-500",
  ]}
  tooltip={recording ? $t("screen.toolbar.stopRecording") : $t("screen.toolbar.startRecording")}
  onclick={handleClick}>
  {#if recording}
    <CircleDot class="animate-pulse" />
  {:else}
    <Video />
  {/if}
</ButtonTooltip>
