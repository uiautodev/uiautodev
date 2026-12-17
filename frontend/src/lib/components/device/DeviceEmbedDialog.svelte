<script lang="ts">
  import { base } from "$app/paths";
  import { t } from "svelte-i18n";
  import { Check, Copy, ExternalLink, X } from "lucide-svelte";
  import EnsoIcon from "$lib/components/icons/enso.svelte";
  import { Button, buttonVariants } from "$lib/components/ui/button/index.js";
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import { UseClipboard } from "$lib/hooks/use-clipboard.svelte";
  import { cn } from "$lib/utils.js";
  import { embedIframeCode, embedPath, embedUrl, type EmbedMode } from "$lib/utils/embed";

  let { deviceId, class: className }: { deviceId: string; class?: string } = $props();

  let open = $state(false);
  let mode = $state<EmbedMode>("readonly");
  const clipboard = new UseClipboard({ delay: 1500 });
  const origin = $derived(typeof window === "undefined" ? "" : window.location.origin);
  const url = $derived(embedUrl(origin, base, deviceId, mode));
  const iframeCode = $derived(embedIframeCode(url));

  const modeOptions: Array<{ value: EmbedMode; labelKey: string; descKey: string }> = [
    { value: "readonly", labelKey: "embed.modeReadonly", descKey: "embed.modeReadonlyDesc" },
    { value: "control", labelKey: "embed.modeControl", descKey: "embed.modeControlDesc" },
  ];
</script>

<Dialog.Root bind:open>
  <Dialog.Trigger>
    {#snippet child({ props })}
      <Button
        {...props}
        variant="ghost"
        size="icon"
        aria-label={$t("embed.open")}
        title={$t("embed.open")}
        class={cn("shrink-0", className)}>
        <EnsoIcon />
      </Button>
    {/snippet}
  </Dialog.Trigger>
  <Dialog.Content class="sm:max-w-xl">
    <Dialog.Header>
      <Dialog.Title>{$t("embed.dialogTitle")}</Dialog.Title>
      <Dialog.Description>{$t("embed.dialogDescription")}</Dialog.Description>
    </Dialog.Header>
    <div class="space-y-4">
      <div class="space-y-2">
        <p class="text-sm font-medium">{$t("embed.mode")}</p>
        <div class="grid gap-2 sm:grid-cols-2">
          {#each modeOptions as option (option.value)}
            <button
              type="button"
              aria-pressed={mode === option.value}
              onclick={() => (mode = option.value)}
              class={cn(
                "rounded-md border px-3 py-2 text-start text-sm transition-colors",
                mode === option.value
                  ? "border-primary bg-primary/10 text-foreground"
                  : "border-border bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground",
              )}>
              <span class="block font-medium">{$t(option.labelKey)}</span>
              <span class="mt-0.5 block text-xs text-muted-foreground">{$t(option.descKey)}</span>
            </button>
          {/each}
        </div>
      </div>
      <div class="space-y-2">
        <div class="flex items-center justify-between gap-2">
          <p class="text-sm font-medium">{$t("embed.code")}</p>
          <Button variant="outline" size="sm" onclick={() => clipboard.copy(iframeCode)}>
            {#if clipboard.status === "success"}
              <Check />
              {$t("embed.copied")}
            {:else if clipboard.status === "failure"}
              <X />
              {$t("embed.copyFailed")}
            {:else}
              <Copy />
              {$t("embed.copy")}
            {/if}
          </Button>
        </div>
        <pre
          class="overflow-x-auto rounded-md border border-border bg-muted p-3 text-xs whitespace-pre-wrap break-all text-foreground"><code
            >{iframeCode}</code></pre>
      </div>
    </div>
    <Dialog.Footer>
      <a
        class={buttonVariants({ variant: "outline", size: "sm" })}
        href={embedPath(deviceId, mode)}
        target="_blank"
        rel="noopener noreferrer">
        <ExternalLink />
        {$t("embed.preview")}
      </a>
      <Dialog.Close>
        {#snippet child({ props })}
          <Button {...props} size="sm">{$t("embed.close")}</Button>
        {/snippet}
      </Dialog.Close>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
