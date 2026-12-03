<script lang="ts">
  import { t } from "svelte-i18n";
  import type { OpenAPIDocument, OpenAPIParameter } from "$lib/api/openapi";
  import { schemaTypeLabel } from "$lib/api/openapi";

  let {
    parameters,
    doc,
  }: {
    parameters: OpenAPIParameter[];
    doc: OpenAPIDocument;
  } = $props();
</script>

<div class="overflow-x-auto rounded-md border border-border">
  <table class="w-full text-sm">
    <thead class="bg-muted/50 text-xs text-muted-foreground">
      <tr>
        <th class="px-2 py-1.5 text-start font-medium">{$t("api.name")}</th>
        <th class="px-2 py-1.5 text-start font-medium">{$t("api.in")}</th>
        <th class="px-2 py-1.5 text-start font-medium">{$t("api.type")}</th>
        <th class="px-2 py-1.5 text-start font-medium">{$t("api.description")}</th>
      </tr>
    </thead>
    <tbody>
      {#each parameters as parameter (parameter.in + parameter.name)}
        {@const enumValues = parameter.schema?.enum ?? []}
        <tr class="border-t border-border align-top">
          <td class="px-2 py-1.5 font-mono text-xs">{parameter.name}</td>
          <td class="px-2 py-1.5 text-xs text-muted-foreground">{parameter.in}</td>
          <td class="px-2 py-1.5">
            <div class="flex flex-wrap items-center gap-1">
              {#if parameter.required}
                <span class="text-red-600 dark:text-red-400" role="img" aria-label={$t("api.required")} title={$t("api.required")}>*</span>
              {/if}
              <span class="font-mono text-xs">{schemaTypeLabel(doc, parameter.schema)}</span>
              {#each enumValues as value (String(value))}
                <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]"
                  >{String(value)}</span
                >
              {/each}
            </div>
          </td>
          <td class="px-2 py-1.5 text-xs text-muted-foreground">{parameter.description ?? ""}</td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
