<script lang="ts">
  import { t } from "svelte-i18n";
  import ChevronRight from "lucide-svelte/icons/chevron-right";
  import CopyButton from "$lib/components/ui/copy-button/copy-button.svelte";
  import type { OpenAPIDocument, OpenAPISchema } from "$lib/api/openapi";
  import { buildExample } from "$lib/api/openapi";

  let {
    schema,
    doc,
  }: {
    schema: OpenAPISchema;
    doc: OpenAPIDocument;
  } = $props();

  let open = $state(false);
  const example = $derived(JSON.stringify(buildExample(doc, schema), null, 2));
</script>

<div>
  <button
    type="button"
    class="flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
    aria-expanded={open}
    onclick={() => (open = !open)}
  >
    <ChevronRight class="size-3 transition-transform {open ? 'rotate-90' : ''}" />
    {open ? $t("api.hideExample") : $t("api.showExample")}
  </button>
  {#if open}
    <div class="relative mt-2">
      <div class="absolute end-2 top-2">
        <CopyButton text={example} />
      </div>
      <pre
        class="max-h-80 overflow-auto rounded-md border border-border bg-muted/40 p-3 pe-10 font-mono text-xs">{example}</pre>
    </div>
  {/if}
</div>
