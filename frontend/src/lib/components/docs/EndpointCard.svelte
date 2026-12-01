<script lang="ts">
  import { t } from "svelte-i18n";
  import { ChevronDown } from "lucide-svelte";
  import { CopyButton } from "$lib/components/ui/copy-button/index.js";
  import { baseURL } from "$lib/api/api.js";
  import type { APIDocEndpoint, APIDocField, APIDocParam } from "$lib/api/schemas.js";
  import MethodBadge from "./MethodBadge.svelte";
  import TryItOut from "./TryItOut.svelte";

  let { endpoint }: { endpoint: APIDocEndpoint } = $props();

  let expanded = $state(false);

  const authKeys: Record<string, string> = {
    public: "docs.auth.public",
    session: "docs.auth.session",
    management: "docs.auth.management",
    mcp: "docs.auth.mcp",
    desktop_token: "docs.auth.desktopToken",
    slave_token: "docs.auth.slaveToken",
  };

  const authClass = $derived(
    endpoint.auth === "public"
      ? "border-border text-muted-foreground"
      : "border-amber-300 text-amber-700 dark:border-amber-800 dark:text-amber-300",
  );

  const canTry = $derived(
    endpoint.transport === "http" &&
      endpoint.method !== "ANY" &&
      (!endpoint.body || endpoint.body.content_type === "application/json"),
  );

  const curl = $derived.by(() => {
    const url = `${baseURL}${endpoint.path}`;
    const lines = [`curl -X ${endpoint.method === "ANY" ? "GET" : endpoint.method} '${url}'`];
    if (endpoint.auth === "management") {
      lines.push(`  -H 'Authorization: Bearer <management-token>'`);
    } else if (endpoint.auth === "mcp" || endpoint.auth === "slave_token") {
      lines.push(`  -H 'Authorization: Bearer <token>'`);
    } else if (endpoint.auth === "desktop_token") {
      lines.push(`  -H 'X-Uiautodev-Token: <desktop-token>'`);
    }
    if (endpoint.body) {
      if (endpoint.body.content_type === "application/json") {
        const example = endpoint.body.example !== undefined ? JSON.stringify(endpoint.body.example) : "{}";
        lines.push(`  -H 'Content-Type: application/json'`);
        lines.push(`  -d '${example}'`);
      } else {
        lines.push(`  -F 'file=@/path/to/file'`);
      }
    }
    return lines.join(" \\\n");
  });

  function paramTypeLabel(param: APIDocParam | APIDocField): string {
    if (param.enum?.length) return `${param.type} (${param.enum.join(" | ")})`;
    return param.type;
  }
</script>

<div class="overflow-hidden rounded-lg border border-border bg-card">
  <button
    type="button"
    class="flex w-full items-start gap-3 px-3 py-2.5 text-left transition-colors hover:bg-muted/50"
    onclick={() => (expanded = !expanded)}
    aria-expanded={expanded}>
    <MethodBadge method={endpoint.method} />
    <div class="min-w-0 flex-1">
      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <code class="break-all font-mono text-sm font-medium text-foreground">{endpoint.path}</code>
        {#if endpoint.transport !== "http"}
          <span
            class="rounded bg-sky-100 px-1.5 py-0.5 text-[10px] font-medium text-sky-700 dark:bg-sky-950 dark:text-sky-300">
            {endpoint.transport === "websocket" ? "WebSocket" : "Stream"}
          </span>
        {/if}
      </div>
      <p class="mt-0.5 text-sm text-muted-foreground">{endpoint.summary}</p>
    </div>
    <span class="mt-0.5 shrink-0 rounded border px-1.5 py-0.5 text-[10px] {authClass}">
      {$t(authKeys[endpoint.auth] ?? "docs.auth.public")}
    </span>
    <ChevronDown
      class="mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform {expanded ? 'rotate-180' : ''}" />
  </button>

  {#if expanded}
    <div class="border-t border-border px-3 py-3">
      {#if endpoint.description}
        <p class="mb-3 text-sm leading-relaxed text-muted-foreground">{endpoint.description}</p>
      {/if}

      {#if endpoint.params?.length}
        <h4 class="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">{$t("docs.params")}</h4>
        <div class="mb-3 overflow-x-auto rounded border border-border">
          <table class="w-full text-left text-xs">
            <thead class="bg-muted/50 text-muted-foreground">
              <tr>
                <th class="px-2 py-1.5 font-medium">{$t("docs.name")}</th>
                <th class="px-2 py-1.5 font-medium">{$t("docs.location")}</th>
                <th class="px-2 py-1.5 font-medium">{$t("docs.type")}</th>
                <th class="px-2 py-1.5 font-medium">{$t("docs.required")}</th>
                <th class="px-2 py-1.5 font-medium">{$t("docs.description")}</th>
              </tr>
            </thead>
            <tbody>
              {#each endpoint.params as param (param.in + param.name)}
                <tr class="border-t border-border">
                  <td class="px-2 py-1.5 font-mono text-foreground">{param.name}</td>
                  <td class="px-2 py-1.5 text-muted-foreground">{$t(`docs.paramIn.${param.in}`)}</td>
                  <td class="px-2 py-1.5 font-mono text-muted-foreground">{paramTypeLabel(param)}</td>
                  <td class="px-2 py-1.5 text-muted-foreground">
                    {param.required ? $t("docs.yes") : $t("docs.no")}
                  </td>
                  <td class="px-2 py-1.5 text-muted-foreground">{param.description ?? ""}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

      {#if endpoint.body}
        <h4 class="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
          {$t("docs.requestBody")} <span class="font-mono font-normal">({endpoint.body.content_type})</span>
        </h4>
        {#if endpoint.body.description}
          <p class="mb-2 text-xs text-muted-foreground">{endpoint.body.description}</p>
        {/if}
        {#if endpoint.body.fields?.length}
          <div class="mb-2 overflow-x-auto rounded border border-border">
            <table class="w-full text-left text-xs">
              <thead class="bg-muted/50 text-muted-foreground">
                <tr>
                  <th class="px-2 py-1.5 font-medium">{$t("docs.name")}</th>
                  <th class="px-2 py-1.5 font-medium">{$t("docs.type")}</th>
                  <th class="px-2 py-1.5 font-medium">{$t("docs.required")}</th>
                  <th class="px-2 py-1.5 font-medium">{$t("docs.description")}</th>
                </tr>
              </thead>
              <tbody>
                {#each endpoint.body.fields as field (field.name)}
                  <tr class="border-t border-border">
                    <td class="px-2 py-1.5 font-mono text-foreground">{field.name}</td>
                    <td class="px-2 py-1.5 font-mono text-muted-foreground">{paramTypeLabel(field)}</td>
                    <td class="px-2 py-1.5 text-muted-foreground">{field.required ? $t("docs.yes") : $t("docs.no")}</td>
                    <td class="px-2 py-1.5 text-muted-foreground">{field.description ?? ""}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
        {#if endpoint.body.example !== undefined}
          <pre
            class="mb-3 max-h-72 overflow-auto rounded bg-muted/50 p-2 font-mono text-xs whitespace-pre-wrap break-all">{JSON.stringify(
              endpoint.body.example,
              null,
              2,
            )}</pre>
        {/if}
      {/if}

      {#if endpoint.responses?.length}
        <h4 class="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
          {$t("docs.responses")}
        </h4>
        <div class="space-y-2">
          {#each endpoint.responses as response (response.status)}
            <div class="rounded border border-border">
              <div class="flex items-center gap-2 border-b border-border bg-muted/50 px-2 py-1.5 text-xs">
                <span class="font-mono font-semibold text-foreground">{response.status}</span>
                <span class="text-muted-foreground">{response.description ?? ""}</span>
              </div>
              {#if response.example !== undefined}
                <pre class="max-h-64 overflow-auto p-2 font-mono text-xs whitespace-pre-wrap break-all">{JSON.stringify(
                    response.example,
                    null,
                    2,
                  )}</pre>
              {/if}
            </div>
          {/each}
        </div>
      {/if}

      <div class="mt-3">
        <div class="mb-1 flex items-center justify-between">
          <h4 class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">cURL</h4>
          <CopyButton text={curl} size="icon" class="size-6" />
        </div>
        <pre class="overflow-x-auto rounded bg-muted/50 p-2 font-mono text-xs whitespace-pre">{curl}</pre>
      </div>

      {#if canTry}
        <TryItOut {endpoint} />
      {:else}
        <p class="mt-3 rounded border border-border bg-muted/30 px-2 py-1.5 text-xs text-muted-foreground">
          {$t(endpoint.transport === "http" ? "docs.tryIt.unsupported" : "docs.tryIt.streamUnsupported")}
        </p>
      {/if}
    </div>
  {/if}
</div>
