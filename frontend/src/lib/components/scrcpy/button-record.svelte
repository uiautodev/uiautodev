<script lang="ts">
  import ButtonTooltip from "./button-tooltip.svelte";
  import { CircleDot, Video } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import type { ScreenHandler } from "./types";
  import { screenRecording, toggleScreenRecording } from "$lib/stores/screen-control.svelte";

  interface Props {
    screenHandler: ScreenHandler;
    deviceId: string;
    inline?: boolean;
  }

  let { screenHandler, deviceId, inline = false }: Props = $props();

  let disabled = $derived(!screenHandler.startRecord || !screenHandler.stopRecord);
  let recording = $derived(!!screenRecording[deviceId]);

  async function handleClick() {
    if (disabled) return;
    await toggleScreenRecording(deviceId, screenHandler);
  }
</script>

<ButtonTooltip
  size={inline ? undefined : "sm"}
  variant={inline ? "ghost" : "default"}
  side="bottom"
  {disabled}
  class={[inline ? "h-7 px-2 rounded cursor-pointer" : "cursor-pointer", recording && "text-red-500"]}
  tooltip={recording ? $t("screen.toolbar.stopRecording") : $t("screen.toolbar.startRecording")}
  onclick={handleClick}>
  {#if recording}
    <CircleDot class="animate-pulse" />
  {:else}
    <Video />
  {/if}
</ButtonTooltip>
