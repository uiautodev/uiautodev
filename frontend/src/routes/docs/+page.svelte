<script lang="ts">
  import { onMount } from "svelte";
  import { t } from "svelte-i18n";
  import { Braces, ChevronRight, Search } from "lucide-svelte";
  import AppHeader from "$lib/components/AppHeader.svelte";
  import Input from "$lib/components/ui/input/input.svelte";
  import { getAPIDocs } from "$lib/api/api.js";
  import type { APIDocRoute } from "$lib/api/schemas.js";

  interface TreeNode {
    name: string;
    path: string;
    children: TreeNode[];
    routes: APIDocRoute[];
  }

  interface VisibleNode {
    node: TreeNode;
    depth: number;
  }

  let routes = $state<APIDocRoute[]>([]);
  let loading = $state(true);
  let error = $state("");
  let query = $state("");
  let selected = $state("/api/v1");
  let expanded = $state(new Set<string>(["/api", "/api/v1", "/api/v1/devices"]));

  const filtering = $derived(query.trim().length > 0);
  const filtered = $derived.by(() => {
    const term = query.trim().toLowerCase();
    if (!term) return routes;
    return routes.filter(
      (route) =>
        route.path.toLowerCase().includes(term) ||
        route.method.toLowerCase().includes(term) ||
        route.summary.toLowerCase().includes(term),
    );
  });

  const tree = $derived.by(() => buildTree(filtered));

  // A filtered tree is always fully expanded so matches deeper in the path stay
  // reachable; otherwise only the paths the user opened are flattened.
  const visibleNodes = $derived.by(() => {
    const out: VisibleNode[] = [];
    flatten(tree, 0, out, filtering);
    return out;
  });

  const selectedNode = $derived(findNode(tree, selected) ?? tree);
  const selectedRoutes = $derived(selectedNode?.routes ?? filtered);

  function buildTree(list: APIDocRoute[]): TreeNode {
    const root: TreeNode = { name: "/", path: "/", children: [], routes: [] };
    for (const route of list) {
      root.routes.push(route);
      const segments = route.path.split("/").filter(Boolean);
      let node = root;
      let prefix = "";
      // The final segment is the endpoint itself, not a directory, so only the
      // segments before it become tree folders.
      for (const segment of segments.slice(0, -1)) {
        prefix += "/" + segment;
        let child = node.children.find((candidate) => candidate.path === prefix);
        if (!child) {
          child = { name: segment, path: prefix, children: [], routes: [] };
          node.children.push(child);
        }
        child.routes.push(route);
        node = child;
      }
    }
    sortTree(root);
    return root;
  }

  function sortTree(node: TreeNode) {
    node.children.sort((a, b) => a.name.localeCompare(b.name));
    for (const child of node.children) sortTree(child);
  }

  function flatten(node: TreeNode, depth: number, out: VisibleNode[], forceOpen: boolean) {
    for (const child of node.children) {
      out.push({ node: child, depth });
      if (forceOpen || expanded.has(child.path)) flatten(child, depth + 1, out, forceOpen);
    }
  }

  function findNode(node: TreeNode, path: string): TreeNode | undefined {
    if (node.path === path) return node;
    for (const child of node.children) {
      const found = findNode(child, path);
      if (found) return found;
    }
    return undefined;
  }

  function toggle(path: string) {
    const next = new Set(expanded);
    if (next.has(path)) next.delete(path);
    else next.add(path);
    expanded = next;
  }

  function select(node: TreeNode) {
    selected = node.path;
    if (node.children.length > 0 && !expanded.has(node.path)) toggle(node.path);
  }

  function methodClass(method: string): string {
    switch (method) {
      case "GET":
        return "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
      case "POST":
        return "bg-blue-500/10 text-blue-700 dark:text-blue-300";
      case "PUT":
        return "bg-amber-500/10 text-amber-700 dark:text-amber-300";
      case "PATCH":
        return "bg-orange-500/10 text-orange-700 dark:text-orange-300";
      case "DELETE":
        return "bg-red-500/10 text-red-700 dark:text-red-300";
      default:
        return "bg-muted text-muted-foreground";
    }
  }

  onMount(async () => {
    try {
      routes = (await getAPIDocs()).routes;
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
        <label class="relative ms-auto w-full sm:w-72">
          <span class="sr-only">{$t("api.searchPlaceholder")}</span>
          <Search
            class="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input bind:value={query} class="ps-9" placeholder={$t("api.searchPlaceholder")} />
        </label>
      </div>

      {#if loading}
        <p class="mt-8 text-sm text-muted-foreground">{$t("api.loading")}</p>
      {:else if error}
        <p class="mt-8 text-sm text-destructive">{$t("api.error")}: {error}</p>
      {:else}
        <div class="mt-6 grid gap-6 md:grid-cols-[minmax(13rem,17rem)_minmax(0,1fr)]">
          <aside class="md:sticky md:top-4 md:max-h-[calc(100dvh-8rem)] md:self-start md:overflow-y-auto">
            <nav class="rounded-lg border border-border bg-card p-2" aria-label={$t("api.title")}>
              <ul role="tree" class="text-sm">
                <li>
                  <button
                    type="button"
                    class="flex w-full items-center gap-2 rounded px-2 py-1.5 text-start hover:bg-muted {selected ===
                    '/'
                      ? 'bg-secondary text-secondary-foreground'
                      : ''}"
                    aria-current={selected === "/" ? "true" : undefined}
                    onclick={() => (selected = "/")}>
                    <span class="size-4 shrink-0"></span>
                    <span class="font-medium">{$t("api.title")}</span>
                    <span class="ms-auto text-xs text-muted-foreground">{filtered.length}</span>
                  </button>
                </li>
                {#each visibleNodes as { node, depth } (node.path)}
                  <li>
                    <div
                      class="flex items-center rounded {selected === node.path
                        ? 'bg-secondary text-secondary-foreground'
                        : 'hover:bg-muted'}">
                      {#if node.children.length > 0}
                        <button
                          type="button"
                          class="flex size-7 shrink-0 items-center justify-center rounded hover:bg-background/60"
                          style="margin-inline-start: {depth * 0.75}rem"
                          aria-expanded={filtering || expanded.has(node.path)}
                          aria-label={filtering || expanded.has(node.path)
                            ? $t("api.collapse")
                            : $t("api.expand")}
                          onclick={() => toggle(node.path)}>
                          <ChevronRight
                            class="size-3.5 transition-transform {filtering || expanded.has(node.path)
                              ? 'rotate-90'
                              : ''}" />
                        </button>
                      {:else}
                        <span class="size-7 shrink-0" style="margin-inline-start: {depth * 0.75}rem"></span>
                      {/if}
                      <button
                        type="button"
                        class="flex min-w-0 flex-1 items-center gap-2 px-1 py-1.5 text-start"
                        aria-current={selected === node.path ? "true" : undefined}
                        onclick={() => select(node)}>
                        <span class="truncate font-mono text-xs">{node.name}</span>
                        <span class="ms-auto shrink-0 text-xs text-muted-foreground"
                          >{node.routes.length}</span>
                      </button>
                    </div>
                  </li>
                {/each}
              </ul>
            </nav>
          </aside>

          <section class="min-w-0">
            <div class="flex flex-wrap items-baseline gap-2">
              <h2 class="font-mono text-sm font-semibold">{selectedNode?.path ?? "/"}</h2>
              <span class="text-xs text-muted-foreground"
                >{$t("api.endpointCount", { values: { count: selectedRoutes.length } })}</span>
            </div>

            {#if selectedRoutes.length === 0}
              <p class="mt-4 text-sm text-muted-foreground">
                {filtering ? $t("api.noResults") : $t("api.empty")}
              </p>
            {:else}
              <div class="mt-3 space-y-3">
                {#each selectedRoutes as route (`${route.method} ${route.path}`)}
                  <article class="rounded-lg border border-border bg-card p-4">
                    <div class="flex flex-wrap items-center gap-2">
                      <span
                        class="rounded px-1.5 py-0.5 font-mono text-xs font-semibold {methodClass(
                          route.method,
                        )}">{route.method}</span>
                      <code class="break-all font-mono text-sm">{route.path}</code>
                      {#if route.deprecated}
                        <span class="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
                          >{$t("api.deprecated")}</span>
                      {/if}
                    </div>
                    <p class="mt-2 text-sm">{route.summary}</p>
                    <dl class="mt-3 grid gap-x-3 gap-y-2 text-sm sm:grid-cols-[5rem_minmax(0,1fr)]">
                      <dt class="text-muted-foreground">{$t("api.request")}</dt>
                      <dd class="min-w-0">
                        <code class="break-words font-mono text-xs">{route.request}</code>
                      </dd>
                      <dt class="text-muted-foreground">{$t("api.response")}</dt>
                      <dd class="min-w-0">
                        <code class="break-words font-mono text-xs">{route.response}</code>
                      </dd>
                      {#if route.notes}
                        <dt class="text-muted-foreground">{$t("api.notes")}</dt>
                        <dd class="min-w-0 text-xs">{route.notes}</dd>
                      {/if}
                    </dl>
                  </article>
                {/each}
              </div>
            {/if}
          </section>
        </div>
      {/if}
    </div>
  </main>
</div>
