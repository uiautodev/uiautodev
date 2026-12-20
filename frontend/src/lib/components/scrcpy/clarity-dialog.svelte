<script lang="ts">
  import * as AlertDialog from "$lib/components/ui/alert-dialog/index.js";
  import { Check } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import { DEFAULT_VIDEO_CLARITY, VIDEO_CLARITIES, type VideoClarityId } from "./clarity";

  interface Props {
    active: boolean;
    selected?: VideoClarityId | null;
    onapply?: (value: VideoClarityId) => void;
  }

  let { active = $bindable(false), selected = DEFAULT_VIDEO_CLARITY, onapply }: Props = $props();

  let pending = $state<VideoClarityId>(selected ?? DEFAULT_VIDEO_CLARITY);

  function apply() {
    onapply?.(pending);
    active = false;
  }

  $effect(() => {
    if (active) pending = selected ?? DEFAULT_VIDEO_CLARITY;
  });
</script>

<AlertDialog.Root bind:open={active}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>{$t("screen.clarityDialog.title")}</AlertDialog.Title>
      <AlertDialog.Description>{$t("screen.clarityDialog.description")}</AlertDialog.Description>
    </AlertDialog.Header>

    <div class="space-y-2">
      {#each VIDEO_CLARITIES as option (option.id)}
        <button
          type="button"
          class="flex w-full items-start gap-2 rounded-md border p-2 text-left transition-colors hover:bg-muted {pending ===
          option.id
            ? 'border-primary bg-primary/5'
            : 'border-border'}"
          onclick={() => (pending = option.id)}>
          <span
            class="mt-0.5 inline-flex h-5 w-8 shrink-0 items-center justify-center rounded border border-current text-[10px] font-bold leading-none tracking-tight">
            {option.badge}
          </span>
          <span class="min-w-0 flex-1">
            <span class="block text-sm font-medium">{$t(`screen.clarityDialog.${option.id}`)}</span>
            <span class="block text-xs text-muted-foreground">
              {#if option.id === "hd"}
                {$t("screen.clarityDialog.hdDetail")}
              {:else}
                {$t(`screen.clarityDialog.${option.id}Detail`, {
                  values: {
                    size: option.maxSize,
                    fps: option.maxFps,
                    bitrate: (option.videoBitRate ?? 0) / 1_000_000,
                  },
                })}
              {/if}
            </span>
          </span>
          <Check class="mt-0.5 size-4 shrink-0 {pending === option.id ? 'text-primary' : 'invisible'}" />
        </button>
      {/each}
    </div>

    <AlertDialog.Footer>
      <AlertDialog.Cancel>{$t("screen.clarityDialog.cancel")}</AlertDialog.Cancel>
      <AlertDialog.Action onclick={apply}>{$t("screen.clarityDialog.apply")}</AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
