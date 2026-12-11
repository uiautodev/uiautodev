<script lang="ts">
  import { t } from "svelte-i18n";

  let { value, loading = false }: { value?: string; loading?: boolean } = $props();
</script>

{#if loading && !value}
  <span
    class="inline-block h-3 w-16 animate-pulse rounded bg-muted align-middle"
    aria-label={$t("home.loading")}
    title={$t("home.loading")}></span>
{:else}
  {value || "N/A"}
{/if}
