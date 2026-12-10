<script lang="ts">
  import { AndroidKeyCode } from "@yume-chan/scrcpy";
  import { t } from "svelte-i18n";
  import {
    ArrowLeft,
    CircleDot,
    House,
    Images,
    ListTree,
    Menu,
    Power,
    RotateCw,
    Snowflake,
    Video,
    Volume1,
    Volume2,
  } from "lucide-svelte";
  import * as ContextMenu from "$lib/components/ui/context-menu/index.js";

  interface Props {
    deviceName?: string;
    controlsEnabled?: boolean;
    supportedKeys?: AndroidKeyCode[];
    recording?: boolean;
    canCopyScreenshot?: boolean;
    canRecord?: boolean;
    canFreeze?: boolean;
    frozen?: boolean;
    dumping?: boolean;
    inspecting?: boolean;
    canRotate?: boolean;
    onKey?: (keyCode: AndroidKeyCode) => void;
    onCopyScreenshot?: () => void;
    onToggleRecording?: () => void;
    onToggleFreeze?: () => void;
    onToggleDump?: () => void;
    onRotate?: () => void;
  }

  let {
    deviceName = "",
    controlsEnabled = true,
    supportedKeys = [],
    recording = false,
    canCopyScreenshot = false,
    canRecord = false,
    canFreeze = false,
    frozen = false,
    dumping = false,
    inspecting = false,
    canRotate = false,
    onKey,
    onCopyScreenshot,
    onToggleRecording,
    onToggleFreeze,
    onToggleDump,
    onRotate,
  }: Props = $props();

  const keyItems = $derived([
    { keyCode: AndroidKeyCode.AndroidBack, label: $t("screen.toolbar.back"), icon: ArrowLeft },
    { keyCode: AndroidKeyCode.AndroidHome, label: $t("screen.toolbar.home"), icon: House },
    { keyCode: AndroidKeyCode.AndroidAppSwitch, label: $t("screen.toolbar.recents"), icon: Menu },
    { keyCode: AndroidKeyCode.Power, label: $t("screen.toolbar.power"), icon: Power },
    { keyCode: AndroidKeyCode.VolumeUp, label: $t("screen.toolbar.volumeUp"), icon: Volume2 },
    { keyCode: AndroidKeyCode.VolumeDown, label: $t("screen.toolbar.volumeDown"), icon: Volume1 },
  ]);
</script>

<ContextMenu.Content class="w-52">
  <ContextMenu.Label class="truncate">{deviceName || $t("screen.contextMenu.title")}</ContextMenu.Label>
  <ContextMenu.Separator />
  {#each keyItems as { keyCode, label, icon: Icon } (keyCode)}
    <ContextMenu.Item disabled={!controlsEnabled || !supportedKeys.includes(keyCode)} onSelect={() => onKey?.(keyCode)}>
      <Icon />
      <span>{label}</span>
    </ContextMenu.Item>
  {/each}
  <ContextMenu.Separator />
  <ContextMenu.Item disabled={!canCopyScreenshot} onSelect={() => onCopyScreenshot?.()}>
    <Images />
    <span>{$t("screen.toolbar.copyScreenshot")}</span>
  </ContextMenu.Item>
  <ContextMenu.Item disabled={!canRecord} onSelect={() => onToggleRecording?.()}>
    {#if recording}
      <CircleDot class="animate-pulse text-red-500" />
    {:else}
      <Video />
    {/if}
    <span>{recording ? $t("screen.toolbar.stopRecording") : $t("screen.toolbar.startRecording")}</span>
  </ContextMenu.Item>
  <ContextMenu.Item disabled={!canFreeze} onSelect={() => onToggleFreeze?.()}>
    <Snowflake class={frozen ? "text-green-500" : ""} />
    <span>{$t("screen.toolbar.freeze")}</span>
  </ContextMenu.Item>
  <ContextMenu.Item disabled={dumping} onSelect={() => onToggleDump?.()}>
    <ListTree class={inspecting ? "text-green-500" : ""} />
    <span>{inspecting ? $t("screen.toolbar.exitInspect") : $t("screen.toolbar.dump")}</span>
  </ContextMenu.Item>
  {#if canRotate}
    <ContextMenu.Item onSelect={() => onRotate?.()}>
      <RotateCw />
      <span>{$t("screen.toolbar.rotate")}</span>
    </ContextMenu.Item>
  {/if}
</ContextMenu.Content>
