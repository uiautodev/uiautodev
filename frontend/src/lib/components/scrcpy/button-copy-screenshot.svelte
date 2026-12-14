<script lang="ts">
  import ButtonTooltip from "./button-tooltip.svelte";
  import { Check, Images, X } from "lucide-svelte";
  import { Spinner } from "$lib/components/ui/spinner";
  import { t } from "svelte-i18n";
  import type { CopyStatus } from "$lib/utils/clipboard";
  import { copyScreenshotToClipboard } from "./copy-screenshot.js";

  type Props = {
    snapshot: () => Promise<Blob>;
    // Two-column toolbars in a short pane use the smaller button that fits.
    compact?: boolean;
  };

  let { snapshot, compact = false, ...restProps }: Props = $props();

  let copying = $state(false);
  let status = $state<CopyStatus | "">("");

  async function copyScreenshot() {
    copying = true;
    status = await copyScreenshotToClipboard(snapshot);
    copying = false;
    setTimeout(() => (status = ""), 2000);
  }
</script>

<ButtonTooltip
  {...restProps}
  size="sm"
  variant="ghost"
  side="right"
  tooltip={$t("screen.toolbar.copyScreenshot")}
  onclick={copyScreenshot}
  class={[compact ? "size-7" : "size-8", "shrink-0 cursor-pointer rounded p-0"]}>
  {#if copying}
    <Spinner />
  {:else if status === "failure"}
    <X class="text-red-500" />
  {:else if status === "success"}
    <Check />
  {:else}
    <Images />
  {/if}
</ButtonTooltip>
