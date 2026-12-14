<script lang="ts">
  import { onMount } from "svelte";
  import { t } from "svelte-i18n";
  import { Braces, ChevronRight, Database, ExternalLink, Search } from "lucide-svelte";
  import AppHeader from "$lib/components/AppHeader.svelte";
  import Input from "$lib/components/ui/input/input.svelte";
  import EndpointCard from "$lib/components/api-docs/EndpointCard.svelte";
  import SchemaTable from "$lib/components/api-docs/SchemaTable.svelte";
  import { methodBadgeClass } from "$lib/components/api-docs/method";
  import { baseURL, getOpenAPIDocument } from "$lib/api/api.js";
  import { isWailsEnv, openExternalURL } from "$lib/compat";
  import { buildTree, findTreeNode, iterateEndpoints } from "$lib/api/openapi.js";
  import type {
    ApiTreeLeaf,
    ApiTreeNode,
    OpenAPIDocument,
    OpenAPIEndpoint,
  } from "$lib/api/openapi.js";

  interface VisibleDirectory {
    kind: "directory";
    node: ApiTreeNode;
    depth: number;
  }

  interface VisibleLeaf {
    kind: "leaf";
    leaf: ApiTreeLeaf;
    depth: number;
  }

  type VisibleRow = VisibleDirectory | VisibleLeaf;

  let apiDoc = $state<OpenAPIDocument | null>(null);
  let loading = $state(true);
  let error = $state("");
  let query = $state("");
  let selected = $state("/api/v1");
  let selectedLeaf = $state<OpenAPIEndpoint | null>(null);
  let expanded = $state(new Set<string>(["/api", "/api/v1", "/api/v1/devices"]));
  let view = $state<"endpoints" | "schemas">("endpoints");

  const endpoints = $derived(apiDoc ? iterateEndpoints(apiDoc) : []);
  const filtering = $derived(query.trim().length > 0);

  const filtered = $derived.by(() => {
    const term = query.trim().toLowerCase();
    if (!term) return endpoints;
    return endpoints.filter(
      (endpoint) =>
        endpoint.path.toLowerCase().includes(term) ||
        endpoint.method.toLowerCase().includes(term) ||
        (endpoint.summary ?? "").toLowerCase().includes(term) ||
        (endpoint.tags ?? []).some((tag) => tag.toLowerCase().includes(term)),
    );
  });

  const tree = $derived(buildTree(filtered));

  // A filtered tree is always fully expanded so matches deeper in the path stay
  // reachable; otherwise only the paths the user opened are flattened.
  const visibleNodes = $derived.by(() => {
    const out: VisibleRow[] = [];
    flatten(tree, 0, out, filtering);
    return out;
  });

  const selectedNode = $derived(findTreeNode(tree, selected) ?? tree);
  // A search is global: keep the selected directory highlighted in the tree,
  // but list every match instead of only the matches under that directory.
  const selectedEndpoints = $derived(
    filtering
      ? filtered
      : selectedLeaf
        ? [selectedLeaf]
        : (selectedNode?.endpoints ?? filtered),
  );

  const schemaEntries = $derived.by(() => {
    const term = query.trim().toLowerCase();
    return Object.entries(apiDoc?.components?.schemas ?? {})
      .filter(([name, schema]) => {
        if (!term) return true;
        return (
          name.toLowerCase().includes(term) ||
          (schema.description ?? "").toLowerCase().includes(term)
        );
      })
      .sort(([a], [b]) => a.localeCompare(b));
  });

  const rawSpecURL = `${baseURL}/openapi.json`;

  function flatten(
    node: ApiTreeNode,
    depth: number,
    out: VisibleRow[],
    forceOpen: boolean,
  ) {
    for (const child of node.children) {
      out.push({ kind: "directory", node: child, depth });
      if (forceOpen || expanded.has(child.path)) flatten(child, depth + 1, out, forceOpen);
    }
    // Leaves only appear while their directory is open, so collapsing a folder
    // keeps the sidebar short even when it holds many endpoints.
    for (const leaf of node.leaves) out.push({ kind: "leaf", leaf, depth });
  }

  function toggle(path: string) {
    const next = new Set(expanded);
    if (next.has(path)) next.delete(path);
    else next.add(path);
    expanded = next;
  }

  function hasChildren(node: ApiTreeNode): boolean {
    return node.children.length > 0 || node.leaves.length > 0;
  }

  function select(node: ApiTreeNode) {
    selected = node.path;
    selectedLeaf = null;
    view = "endpoints";
    if (hasChildren(node) && !expanded.has(node.path)) toggle(node.path);
  }

  function selectLeaf(leaf: ApiTreeLeaf) {
    selectedLeaf = leaf.endpoint;
    view = "endpoints";
  }

  onMount(async () => {
    try {
      apiDoc = await getOpenAPIDocument();
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      loading = false;
    }
  });
</script>

<div class="flex h-full flex-col bg-background">
  <AppHeader active="api" />

  <main class="flex-1 overflow-y-auto">
    <div class="mx-auto max-w-6xl px-4 py-6">
      <div class="flex flex-wrap items-start gap-3">
        <div>
          <h1 class="flex items-center gap-2 text-xl font-semibold">
            <Braces class="size-5" />
            {$t("api.title")}
          </h1>
          <p class="mt-1 text-sm text-muted-foreground">{$t("api.subtitle")}</p>
        </div>
        <div class="ms-auto flex w-full flex-col items-stretch gap-2 sm:w-auto sm:items-end">
          <label class="relative w-full sm:w-72">
            <span class="sr-only">{$t("api.searchPlaceholder")}</span>
            <Search
              class="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input bind:value={query} class="ps-9" placeholder={$t("api.searchPlaceholder")} />
          </label>
          <!-- The desktop webview drops blank targets, so hand the URL to the
               system browser there; the web build keeps a normal link. -->
          <a
            class="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
            href={rawSpecURL}
            target="_blank"
            rel="noreferrer"
            onclick={(event) => {
              if (isWailsEnv()) {
                event.preventDefault();
                void openExternalURL(rawSpecURL);
              }
            }}
          >
            <ExternalLink class="size-3.5" />
            {$t("api.rawSpec")}
          </a>
        </div>
      </div>

      {#if loading}
        <p class="mt-8 text-sm text-muted-foreground">{$t("api.loading")}</p>
      {:else if error}
        <p class="mt-8 text-sm text-destructive">{$t("api.error")}: {error}</p>
      {:else if apiDoc}
        <div class="mt-6 grid gap-6 md:grid-cols-[minmax(13rem,17rem)_minmax(0,1fr)]">
          <aside
            class="md:sticky md:top-4 md:max-h-[calc(100dvh-8rem)] md:self-start md:overflow-y-auto"
          >
            <nav class="rounded-lg border border-border bg-card p-2" aria-label={$t("api.title")}>
              <ul role="tree" class="text-sm">
                <li>
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 rounded px-2 py-1.5 text-start hover:bg-muted {view ===
                      'endpoints' && !selectedLeaf && selected === '/'
                      ? 'bg-secondary text-secondary-foreground'
                      : ''}"
                    aria-current={view === "endpoints" && !selectedLeaf && selected === "/"
                      ? "true"
                      : undefined}
                    onclick={() => {
                      selected = "/";
                      selectedLeaf = null;
                      view = "endpoints";
                    }}
                  >
                    <span class="size-4 shrink-0"></span>
                    <span class="font-medium">{$t("api.title")}</span>
                    <span class="ms-auto text-xs text-muted-foreground">{filtered.length}</span>
                  </button>
                </li>
                {#each visibleNodes as row (`${row.kind}:${row.kind === "directory" ? row.node.path : `${row.leaf.method} ${row.leaf.path}`}`)}
                  <li>
                    {#if row.kind === "directory"}
                      <div
                        class="flex items-center rounded {view === 'endpoints' &&
                        !selectedLeaf &&
                        selected === row.node.path
                          ? 'bg-secondary text-secondary-foreground'
                          : 'hover:bg-muted'}">
                        {#if hasChildren(row.node)}
                          <button
                            type="button"
                            class="flex size-7 shrink-0 items-center justify-center rounded hover:bg-background/60"
                            style="margin-inline-start: {row.depth * 0.75}rem"
                            aria-expanded={filtering || expanded.has(row.node.path)}
                            aria-label={filtering || expanded.has(row.node.path)
                              ? $t("api.collapse")
                              : $t("api.expand")}
                            onclick={() => toggle(row.node.path)}
                          >
                            <ChevronRight
                              class="size-3.5 transition-transform {filtering ||
                              expanded.has(row.node.path)
                                ? 'rotate-90'
                                : ''}"
                            />
                          </button>
                        {:else}
                          <span
                            class="size-7 shrink-0"
                            style="margin-inline-start: {row.depth * 0.75}rem"
                          ></span>
                        {/if}
                        <button
                          type="button"
                          class="flex min-w-0 flex-1 items-center gap-2 px-1 py-1.5 text-start"
                          aria-current={view === "endpoints" &&
                          !selectedLeaf &&
                          selected === row.node.path
                            ? "true"
                            : undefined}
                          onclick={() => select(row.node)}
                        >
                          <span class="truncate font-mono text-xs">{row.node.name}</span>
                          <span class="ms-auto shrink-0 text-xs text-muted-foreground"
                            >{row.node.endpoints.length}</span
                          >
                        </button>
                      </div>
                    {:else}
                      <div
                        class="flex min-w-0"
                        style="padding-inline-start: calc({row.depth * 0.75}rem + 1.75rem)"
                      >
                        <button
                          type="button"
                          class="flex min-w-0 flex-1 items-center gap-2 rounded py-0.5 pe-1 text-start {view ===
                          'endpoints' &&
                          selectedLeaf?.method === row.leaf.method &&
                          selectedLeaf?.path === row.leaf.path
                            ? 'bg-secondary text-secondary-foreground'
                            : 'hover:bg-muted'}"
                          aria-current={view === "endpoints" &&
                          selectedLeaf?.method === row.leaf.method &&
                          selectedLeaf?.path === row.leaf.path
                            ? "true"
                            : undefined}
                          onclick={() => selectLeaf(row.leaf)}
                        >
                          <span
                            class="w-12 shrink-0 rounded px-1 py-0 text-center font-mono text-[9px] leading-4 font-semibold {methodBadgeClass(
                              row.leaf.method,
                            )}">{row.leaf.method.toUpperCase()}</span
                          >
                          <span class="min-w-0 flex-1 truncate font-mono text-xs"
                            >{row.leaf.name}</span
                          >
                        </button>
                      </div>
                    {/if}
                  </li>
                {/each}
                <li class="mt-1 border-t border-border pt-1">
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 rounded px-2 py-1.5 text-start hover:bg-muted {view ===
                    'schemas'
                      ? 'bg-secondary text-secondary-foreground'
                      : ''}"
                    aria-current={view === "schemas" ? "true" : undefined}
                    onclick={() => (view = "schemas")}
                  >
                    <Database class="size-4 shrink-0 text-muted-foreground" />
                    <span class="font-medium">{$t("api.schemas")}</span>
                    <span class="ms-auto text-xs text-muted-foreground">{schemaEntries.length}</span>
                  </button>
                </li>
              </ul>
            </nav>
          </aside>

          <section class="min-w-0">
            {#if view === "schemas"}
              <div class="flex flex-wrap items-baseline gap-2">
                <h2 class="font-mono text-sm font-semibold">{$t("api.schemas")}</h2>
                <span class="text-xs text-muted-foreground"
                  >{$t("api.schemasCount", { values: { count: schemaEntries.length } })}</span
                >
              </div>
              {#if schemaEntries.length === 0}
                <p class="mt-4 text-sm text-muted-foreground">{$t("api.noSchemas")}</p>
              {:else}
                <div class="mt-3 space-y-3">
                  {#each schemaEntries as [name, schema] (name)}
                    <article class="rounded-lg border border-border bg-card p-4">
                      <div class="flex items-center gap-2">
                        <Database class="size-4 text-muted-foreground" />
                        <h3 class="font-mono text-sm font-semibold">{name}</h3>
                      </div>
                      {#if schema.description}
                        <p class="mt-1 text-xs text-muted-foreground">{schema.description}</p>
                      {/if}
                      <div class="mt-3">
                        <SchemaTable schema={schema} doc={apiDoc} rootName={name} />
                      </div>
                    </article>
                  {/each}
                </div>
              {/if}
            {:else}
              <div class="flex flex-wrap items-baseline gap-2">
                <h2 class="font-mono text-sm font-semibold"
                  >{filtering
                    ? $t("api.searchResults")
                    : selectedLeaf
                      ? `${selectedLeaf.method.toUpperCase()} ${selectedLeaf.path}`
                      : (selectedNode?.path ?? "/")}</h2
                >
                <span class="text-xs text-muted-foreground"
                  >{$t("api.endpointCount", { values: { count: selectedEndpoints.length } })}</span
                >
              </div>

              {#if selectedEndpoints.length === 0}
                <p class="mt-4 text-sm text-muted-foreground">
                  {filtering ? $t("api.noResults") : $t("api.empty")}
                </p>
              {:else}
                <div class="mt-3 space-y-3">
                  {#each selectedEndpoints as endpoint (`${endpoint.method} ${endpoint.path}`)}
                    <EndpointCard {endpoint} doc={apiDoc} />
                  {/each}
                </div>
              {/if}
            {/if}
          </section>
        </div>
      {/if}
    </div>
  </main>
</div>
