<script lang="ts">
  import { AndroidKeyCode, AndroidKeyEventAction, AndroidKeyEventMeta } from "@yume-chan/scrcpy";
  import { BrushCleaning, Cpu, Crop, ListTree, Volume1, Volume2 } from "lucide-svelte";
  import * as ButtonGroup from "$lib/components/ui/button-group/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Spinner } from "$lib/components/ui/spinner";
  import Separator from "$lib/components/ui/separator/separator.svelte";
  import RotatePhone from "$lib/components/icons/rotatephone.svelte";
  import ButtonCopyScreenshot from "$lib/components/scrcpy/button-copy-screenshot.svelte";
  import ButtonRecord from "$lib/components/scrcpy/button-record.svelte";
  import ButtonTooltip from "$lib/components/scrcpy/button-tooltip.svelte";
  import { deviceStore } from "$lib/stores/device.svelte";
  import { screenControls } from "$lib/stores/screen-control.svelte";
  import { getScreenMode, ScreenMode } from "$lib/stores/screen-mode.svelte";
  import { t } from "svelte-i18n";

  const { deviceId, ...restProps } = $props();

  const screen = $derived(screenControls[deviceId]);
  const mode = $derived(getScreenMode(deviceId));
  // Mirror the screen's own controlsEnabled so the toolbar is disabled exactly
  // when taps would be ignored.
  const controlsEnabled = $derived(
    !!screen && screen.control && mode !== ScreenMode.Readonly && !deviceStore.dumpImage && !deviceStore.node,
  );

  const volumeButtons = $derived([
    { keyCode: AndroidKeyCode.VolumeUp, tooltip: $t("screen.toolbar.volumeUp"), icon: Volume2 },
    { keyCode: AndroidKeyCode.VolumeDown, tooltip: $t("screen.toolbar.volumeDown"), icon: Volume1 },
  ]);

  async function inputKeyEvent(keyCode: AndroidKeyCode) {
    if (!screen) return;
    await screen.handler.injectKeyCode({
      action: AndroidKeyEventAction.Down,
      keyCode,
      repeat: 0,
      metaState: AndroidKeyEventMeta.None,
    });
    await screen.handler.injectKeyCode({
      action: AndroidKeyEventAction.Up,
      keyCode,
      repeat: 0,
      metaState: AndroidKeyEventMeta.None,
    });
  }

  async function dumpHierarchy() {
    if (!screen) return;
    try {
      deviceStore.freezeScreen(screen.handler.snapshot);
      await deviceStore.dumpHierarchy();
    } catch (e) {
      console.error("Failed to dump UI hierarchy:", e);
    }
  }

  function clearHierarchy() {
    deviceStore.dumpImage = null;
    deviceStore.node = null;
    deviceStore.nodeSelected = null;
  }

  async function snapshot(): Promise<Blob> {
    // The registered snapshot keeps screen.svelte's canvas fallback, so
    // TinyH264 (no WebCodecs) and failed iOS screenshots still copy the
    // last drawn frame instead of erroring.
    const blob = await screen?.snapshot();
    if (!blob) {
      throw new Error("Failed to capture screenshot");
    }
    return blob;
  }
</script>

{#if screen}
  <Card.Root {...restProps}>
    <Card.Header>
      <Card.Title>{$t("device.screenControls.title")}</Card.Title>
    </Card.Header>
    <Card.Content>
      <ButtonGroup.Root class="flex-wrap justify-start">
        {#each volumeButtons as { keyCode, tooltip, icon: Icon } (keyCode)}
          {#if screen.supportedKeys.includes(keyCode)}
            <ButtonTooltip disabled={!controlsEnabled} size="sm" {tooltip} onclick={() => inputKeyEvent(keyCode)}>
              <Icon />
            </ButtonTooltip>
          {/if}
        {/each}
        {#if screen.handler.rotateDevice}
          <ButtonTooltip
            disabled={!controlsEnabled}
            size="sm"
            tooltip={$t("screen.toolbar.rotate")}
            onclick={() => screen.handler.rotateDevice?.()}>
            <RotatePhone />
          </ButtonTooltip>
        {/if}
        {#if screen.encoderPicker}
          <ButtonTooltip
            size="sm"
            tooltip={$t("screen.toolbar.encoder")}
            class={[screen.encoderActive && "text-green-500"]}
            onclick={screen.openEncoder}>
            <Cpu />
          </ButtonTooltip>
        {/if}
        <Separator orientation="vertical" class="self-stretch" />
        <ButtonTooltip
          size="sm"
          tooltip={$t("screen.toolbar.crop")}
          class={[screen.cropActive && "text-green-500"]}
          onclick={screen.openCrop}>
          <Crop />
        </ButtonTooltip>
        <Separator orientation="vertical" class="self-stretch" />
        <ButtonTooltip
          disabled={deviceStore.dumping}
          size="sm"
          class={["cursor-pointer", deviceStore.node && "text-green-500"]}
          tooltip={$t("screen.toolbar.dump")}
          onclick={dumpHierarchy}>
          {#if deviceStore.dumping}
            <Spinner />
          {:else}
            <ListTree />
          {/if}
        </ButtonTooltip>
        <ButtonTooltip size="sm" tooltip={$t("screen.toolbar.clearHierarchy")} onclick={clearHierarchy}>
          <BrushCleaning />
        </ButtonTooltip>
        <Separator orientation="vertical" class="self-stretch" />
        <ButtonCopyScreenshot {snapshot} />
        <ButtonRecord screenHandler={screen.handler} {deviceId} />
      </ButtonGroup.Root>
    </Card.Content>
  </Card.Root>
{/if}
