<script lang="ts">
  import ButtonTooltip from "./button-tooltip.svelte";
  import { Check, Images, X } from "lucide-svelte";
  import { Spinner } from "$lib/components/ui/spinner";
  import { t } from "svelte-i18n";
  import type { CopyStatus } from "$lib/utils/clipboard";
  import { copyScreenshotToClipboard } from "./copy-screenshot.js";

  type Props = {
    snapshot: () => Promise<Blob>;
    inline?: boolean;
  };

  let { snapshot, inline = false, ...restProps }: Props = $props();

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
  size={inline ? undefined : "sm"}
  variant={inline ? "ghost" : "default"}
  side="bottom"
  tooltip={$t("screen.toolbar.copyScreenshot")}
  onclick={copyScreenshot}
  class={inline ? "h-7 px-2 rounded cursor-pointer" : "cursor-pointer"}>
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
