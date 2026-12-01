<script lang="ts">
  import { onMount } from "svelte";
  import { t } from "svelte-i18n";
  import { BookOpenText, RefreshCw, Search } from "lucide-svelte";
  import { Input } from "$lib/components/ui/input/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { getAPIDocs } from "$lib/api/api.js";
  import type { APIDocCatalog, APIDocEndpoint, APIDocTag, DocTag } from "$lib/api/schemas.js";
  import EndpointCard from "./EndpointCard.svelte";

  type MethodFilter = "ALL" | "GET" | "POST" | "PUT" | "PATCH" | "DELETE" | "ANY" | "WS";

  const METHOD_FILTERS: MethodFilter[] = ["ALL", "GET", "POST", "PUT", "PATCH", "DELETE", "ANY", "WS"];

  let catalog = $state<APIDocCatalog>();
  let loading = $state(true);
  let error = $state("");
  let query = $state("");
  let methodFilter = $state<MethodFilter>("ALL");
  let activeTag = $state<DocTag>();

  async function load() {
    loading = true;
    error = "";
    try {
      catalog = await getAPIDocs();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : String(cause);
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void load();
  });

  function matches(endpoint: APIDocEndpoint): boolean {
    if (methodFilter === "WS") {
      if (endpoint.transport === "http") return false;
    } else if (methodFilter !== "ALL" && endpoint.method !== methodFilter) {
      return false;
    }
    const text = query.trim().toLowerCase();
    if (!text) return true;
    return [endpoint.path, endpoint.summary, endpoint.description ?? "", endpoint.tag, endpoint.method]
      .join(" ")
      .toLowerCase()
      .includes(text);
  }

  const groups = $derived.by(() => {
    const data = catalog;
    if (!data) return [];
    return data.tags
      .map((tag: APIDocTag) => ({
        tag,
        endpoints: data.endpoints.filter((endpoint) => endpoint.tag === tag.key && matches(endpoint)),
      }))
      .filter((group) => group.endpoints.length > 0);
  });

  const totalCount = $derived(groups.reduce((sum, group) => sum + group.endpoints.length, 0));

  function countsFor(tag: APIDocTag): number {
    if (!catalog) return 0;
    return catalog.endpoints.filter((endpoint) => endpoint.tag === tag.key && matches(endpoint)).length;
  }

  function jumpTo(tag: DocTag) {
    activeTag = tag;
    document.getElementById(`docs-tag-${tag}`)?.scrollIntoView({ behavior: "smooth", block: "start" });
  }
</script>

<div class="mx-auto max-w-6xl px-4 py-6">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <h1 class="flex items-center gap-2 text-xl font-semibold text-foreground">
        <BookOpenText class="size-5" />
        {$t("docs.title")}
      </h1>
      <p class="mt-1 max-w-2xl text-sm text-muted-foreground">{$t("docs.subtitle")}</p>
    </div>
    {#if catalog}
      <div class="flex items-center gap-2 text-xs text-muted-foreground">
        <span class="rounded border border-border px-2 py-1 font-mono">v{catalog.version}</span>
        <span>{$t("docs.endpointCount", { values: { count: catalog.endpoints.length } })}</span>
        <Button variant="ghost" size="icon" onclick={load} aria-label={$t("common.refresh")}>
          <RefreshCw class="size-4" />
        </Button>
      </div>
    {/if}
  </div>

  {#if loading}
    <div class="mt-10 flex items-center justify-center text-sm text-muted-foreground">{$t("docs.loading")}</div>
  {:else if error}
    <div class="mt-10 flex flex-col items-center gap-3 text-sm">
      <p class="text-rose-600 dark:text-rose-400">{$t("docs.loadFailed", { values: { error } })}</p>
      <Button variant="outline" size="sm" onclick={load}>{$t("common.refresh")}</Button>
    </div>
  {:else if catalog}
    <div class="mt-5 flex flex-col gap-3">
      <div class="relative">
        <Search class="pointer-events-none absolute start-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input bind:value={query} placeholder={$t("docs.searchPlaceholder")} class="ps-8" />
      </div>
      <div class="flex flex-wrap gap-1.5">
        {#each METHOD_FILTERS as filter (filter)}
          <button
            type="button"
            class="rounded border px-2 py-0.5 font-mono text-xs transition-colors {methodFilter === filter
              ? 'border-primary bg-primary text-primary-foreground'
              : 'border-border text-muted-foreground hover:bg-muted'}"
            onclick={() => (methodFilter = filter)}>
            {filter === "WS" ? "WS/STREAM" : filter}
          </button>
        {/each}
      </div>
    </div>

    <div class="mt-5 flex gap-6">
      <aside class="hidden w-52 shrink-0 self-start lg:block">
        <nav class="sticky top-0 space-y-0.5">
          {#each catalog.tags as tag (tag.key)}
            {@const count = countsFor(tag)}
            {#if count > 0}
              <button
                type="button"
                class="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-sm transition-colors {activeTag ===
                tag.key
                  ? 'bg-secondary text-secondary-foreground'
                  : 'text-muted-foreground hover:bg-muted'}"
                onclick={() => jumpTo(tag.key)}>
                <span>{$t(`docs.tags.${tag.key}`)}</span>
                <span class="font-mono text-xs opacity-70">{count}</span>
              </button>
            {/if}
          {/each}
        </nav>
      </aside>

      <div class="min-w-0 flex-1 space-y-8">
        {#if totalCount === 0}
          <div class="rounded-lg border border-border px-4 py-10 text-center text-sm text-muted-foreground">
            {$t("docs.noResult")}
          </div>
        {/if}
        {#each groups as group (group.tag.key)}
          <section id={`docs-tag-${group.tag.key}`} class="scroll-mt-4">
            <div class="mb-2 flex items-baseline gap-2">
              <h2 class="text-base font-semibold text-foreground">{$t(`docs.tags.${group.tag.key}`)}</h2>
              <span class="text-xs text-muted-foreground">{group.tag.description}</span>
              <span class="ms-auto font-mono text-xs text-muted-foreground">{group.endpoints.length}</span>
            </div>
            <div class="space-y-1.5">
              {#each group.endpoints as endpoint (endpoint.method + endpoint.path)}
                <EndpointCard {endpoint} />
              {/each}
            </div>
          </section>
        {/each}
      </div>
    </div>
  {/if}
</div>
