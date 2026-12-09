<script lang="ts">
  import { t } from "svelte-i18n";
  import type { OpenAPIDocument, OpenAPIEndpoint } from "$lib/api/openapi";
  import { otherResponses, primaryResponse, responseContents } from "$lib/api/openapi";
  import ParametersTable from "./ParametersTable.svelte";
  import SchemaExample from "./SchemaExample.svelte";
  import SchemaTable from "./SchemaTable.svelte";

  let {
    endpoint,
    doc,
  }: {
    endpoint: OpenAPIEndpoint;
    doc: OpenAPIDocument;
  } = $props();

  const parameters = $derived(endpoint.parameters ?? []);
  const requestEntries = $derived(Object.entries(endpoint.requestBody?.content ?? {}));
  const requestMedia = $derived(requestEntries[0]);
  const primary = $derived(primaryResponse(endpoint.responses));
  const primaryMedia = $derived(responseContents(primary[1]));
  const other = $derived(otherResponses(endpoint.responses));

  function methodClass(method: string): string {
    switch (method.toLowerCase()) {
      case "get":
        return "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
      case "post":
        return "bg-blue-500/10 text-blue-700 dark:text-blue-300";
      case "put":
        return "bg-amber-500/10 text-amber-700 dark:text-amber-300";
      case "patch":
        return "bg-orange-500/10 text-orange-700 dark:text-orange-300";
      case "delete":
        return "bg-red-500/10 text-red-700 dark:text-red-300";
      default:
        return "bg-muted text-muted-foreground";
    }
  }
</script>

<article class="rounded-lg border border-border bg-card p-4">
  <div class="flex flex-wrap items-center gap-2">
    <span
      class="rounded px-1.5 py-0.5 font-mono text-xs font-semibold {methodClass(endpoint.method)}"
      >{endpoint.method.toUpperCase()}</span
    >
    <code class="break-all font-mono text-sm">{endpoint.path}</code>
    {#if endpoint.deprecated}
      <span class="rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
        >{$t("api.deprecated")}</span
      >
    {/if}
    {#if endpoint["x-websocket"]}
      <span class="rounded bg-violet-500/10 px-1.5 py-0.5 text-xs text-violet-700 dark:text-violet-300"
        >{$t("api.websocket")}</span
      >
    {/if}
    {#if endpoint["x-stream"]}
      <span class="rounded bg-cyan-500/10 px-1.5 py-0.5 text-xs text-cyan-700 dark:text-cyan-300"
        >{$t("api.stream")}</span
      >
    {/if}
  </div>

  <p class="mt-2 text-sm">{endpoint.summary}</p>
  {#if endpoint.description}
    <p class="mt-2 text-sm text-muted-foreground">{endpoint.description}</p>
  {/if}

  {#if parameters.length > 0}
    <section class="mt-4">
      <h4 class="mb-2 text-xs font-medium text-muted-foreground">{$t("api.parameters")}</h4>
      <ParametersTable {parameters} {doc} />
    </section>
  {/if}

  {#if requestEntries.length > 0}
    <section class="mt-4">
      <div class="mb-2 flex flex-wrap items-center gap-2">
        <h4 class="text-xs font-medium text-muted-foreground">{$t("api.requestBody")}</h4>
        <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]">{requestMedia?.[0]}</span>
      </div>
      {#if requestMedia?.[1]?.description}
        <p class="mb-2 text-xs text-muted-foreground">{requestMedia[1].description}</p>
      {/if}
      <SchemaTable schema={requestMedia?.[1]?.schema ?? {}} {doc} />
      {#if requestMedia?.[1]?.schema}
        <div class="mt-2">
          <SchemaExample schema={requestMedia[1].schema} {doc} />
        </div>
      {/if}
    </section>
  {/if}

  <section class="mt-4">
    <h4 class="mb-2 text-xs font-medium text-muted-foreground">{$t("api.responses")}</h4>
    <div class="rounded-md border border-border">
      <div class="flex flex-wrap items-center gap-2 border-b border-border bg-muted/30 px-3 py-2">
        <span class="rounded bg-emerald-500/10 px-1.5 py-0.5 font-mono text-xs font-semibold text-emerald-700 dark:text-emerald-300"
          >{primary[0]}</span
        >
        <span class="text-xs text-muted-foreground">{primary[1].description ?? ""}</span>
        {#if primaryMedia.length > 0}
          <span class="ms-auto flex flex-wrap gap-1">
            {#each primaryMedia as [contentType] (contentType)}
              <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]"
                >{contentType}</span
              >
            {/each}
          </span>
        {/if}
      </div>
      <div class="p-3">
        {#if primaryMedia.length > 0}
          <div class="space-y-4">
            {#each primaryMedia as [contentType, media] (contentType)}
              <div>
                {#if primaryMedia.length > 1}
                  <div class="mb-2 font-mono text-[10px] text-muted-foreground">{contentType}</div>
                {/if}
                {#if media?.schema}
                  <SchemaTable schema={media.schema} {doc} />
                  {#if media.description}
                    <p class="mt-2 text-xs text-muted-foreground">{media.description}</p>
                  {/if}
                  <div class="mt-2">
                    <SchemaExample schema={media.schema} {doc} />
                  </div>
                {:else if media?.description}
                  <p class="text-xs text-muted-foreground">{media.description}</p>
                {/if}
              </div>
            {/each}
          </div>
        {:else}
          <p class="text-xs text-muted-foreground">{$t("api.noContent")}</p>
        {/if}
      </div>
    </div>

    {#if other.length > 0}
      <details class="mt-2 rounded-md border border-border">
        <summary class="cursor-pointer px-3 py-2 text-xs text-muted-foreground">
          {$t("api.otherResponses", { values: { count: other.length } })}
        </summary>
        <div class="space-y-3 border-t border-border p-3">
          {#each other as [code, response] (code)}
            {@const contents = responseContents(response)}
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{code}</span>
                <span class="text-xs text-muted-foreground">{response.description ?? ""}</span>
                {#if contents.length > 0}
                  <span class="ms-auto flex flex-wrap gap-1">
                    {#each contents as [contentType] (contentType)}
                      <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]"
                        >{contentType}</span
                      >
                    {/each}
                  </span>
                {/if}
              </div>
              {#each contents as [contentType, media] (contentType)}
                {#if media?.schema}
                  <div class="mt-2">
                    {#if contents.length > 1}
                      <div class="mb-1 font-mono text-[10px] text-muted-foreground"
                        >{contentType}</div
                      >
                    {/if}
                    <SchemaTable schema={media.schema} {doc} />
                  </div>
                {/if}
              {/each}
            </div>
          {/each}
        </div>
      </details>
    {/if}
  </section>
</article>
