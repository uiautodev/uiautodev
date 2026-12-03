<script lang="ts">
  import DumpOverlay from "../dump-overlay.svelte";
  import { deviceStore } from "$lib/stores/device.svelte";

  interface Props {
    screenWidth: number;
    screenHeight: number;
    canvasWidth: number;
    canvasHeight: number;
  }

  let { screenWidth, screenHeight, canvasWidth, canvasHeight }: Props = $props();

  // Dump mode is active when there's a frozen screen image or a UI hierarchy dump
  let active = $derived(!!deviceStore.dumpImage || !!deviceStore.node);
</script>

{#if active}
  <DumpOverlay
    image={deviceStore.dumpImage}
    style={`width: ${canvasWidth}px; height: ${canvasHeight}px`}
    class={[
      "absolute",
      "rounded-md",
      "max-h-full",
      "ring-1 ring-border ring-inset",
      !deviceStore.node && "pointer-events-none",
      !!deviceStore.dumpImage && "ring-2 ring-blue-500",
    ]}
    node={deviceStore.node}
    width={screenWidth}
    height={screenHeight} />
{/if}
