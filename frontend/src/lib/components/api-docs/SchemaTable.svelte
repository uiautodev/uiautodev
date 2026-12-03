<script lang="ts">
  import { t } from "svelte-i18n";
  import ChevronRight from "lucide-svelte/icons/chevron-right";
  import type { OpenAPIDocument, OpenAPISchema } from "$lib/api/openapi";
  import { decodeRef, isExpandable, resolveSchema, schemaTypeLabel } from "$lib/api/openapi";

  let {
    schema,
    doc,
    rootName = "",
    level = 0,
  }: {
    schema: OpenAPISchema;
    doc: OpenAPIDocument;
    rootName?: string;
    level?: number;
  } = $props();

  let expanded = $state(new Set<string>());

  function toggle(key: string) {
    const next = new Set(expanded);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    expanded = next;
  }

  function fieldDescription(property: OpenAPISchema, resolved: OpenAPISchema): string {
    return property.description ?? resolved.description ?? "";
  }
</script>

{#snippet renderSchema(
  current: OpenAPISchema,
  prefix: string,
  depth: number,
  seen: string[],
)}
  {@const refName = current.$ref ? decodeRef(current.$ref) : ""}
  {@const recursive = refName !== "" && seen.includes(refName)}
  {@const resolved = resolveSchema(doc, current)}
  {#if recursive}
    <div class="flex flex-wrap items-center gap-2 py-1 text-xs">
      <span class="font-mono">{refName}</span>
      <span class="text-muted-foreground">{$t("api.recursive")}</span>
    </div>
  {:else if resolved.oneOf && resolved.oneOf.length > 1}
    <div class="space-y-2">
      {#each resolved.oneOf as variant, index}
        <div class="rounded-md border border-border bg-muted/20 p-2">
          <p class="mb-1 text-xs text-muted-foreground">
            {$t("api.option", { values: { index: index + 1 } })}
          </p>
          {@render renderSchema(
            variant,
            `${prefix}.${index}`,
            depth,
            [...seen, refName].filter(Boolean),
          )}
        </div>
      {/each}
    </div>
  {:else if resolved.type === "array" || resolved.items}
    <div>
      <p class="mb-1 text-xs text-muted-foreground">{$t("api.arrayOf")}</p>
      {@render renderSchema(
        resolved.items ?? {},
        `${prefix}[]`,
        depth,
        [...seen, refName].filter(Boolean),
      )}
    </div>
  {:else if Object.keys(resolved.properties ?? {}).length > 0 || resolved.additionalProperties}
    <div class="overflow-x-auto rounded-md border border-border">
      <table class="w-full text-sm">
        {#if depth === 0}
          <thead class="bg-muted/50 text-xs text-muted-foreground">
            <tr>
              <th class="px-2 py-1.5 text-start font-medium">{$t("api.field")}</th>
              <th class="px-2 py-1.5 text-start font-medium">{$t("api.type")}</th>
              <th class="px-2 py-1.5 text-start font-medium">{$t("api.description")}</th>
            </tr>
          </thead>
        {/if}
        <tbody>
          {#each Object.entries(resolved.properties ?? {}) as [name, property] (name)}
            {@const propertyResolved = resolveSchema(doc, property)}
            {@const key = `${prefix}.${name}`}
            {@const expandable = isExpandable(propertyResolved)}
            {@const enumValues = property.enum ?? propertyResolved.enum ?? []}
            <tr class="border-t border-border align-top">
              <td class="px-2 py-1.5 font-mono text-xs">{name}</td>
              <td class="px-2 py-1.5">
                <div class="flex flex-wrap items-center gap-1">
                  {#if resolved.required?.includes(name)}
                    <span class="text-red-600 dark:text-red-400" role="img" aria-label={$t("api.required")} title={$t("api.required")}>*</span>
                  {/if}
                  {#if expandable}
                    <button
                      type="button"
                      class="flex items-center gap-1 rounded text-xs hover:text-foreground"
                      aria-expanded={expanded.has(key)}
                      onclick={() => toggle(key)}
                    >
                      <ChevronRight
                        class="size-3 transition-transform {expanded.has(key) ? 'rotate-90' : ''}"
                      />
                      <span class="font-mono">{schemaTypeLabel(doc, property)}</span>
                    </button>
                  {:else}
                    <span class="font-mono text-xs">{schemaTypeLabel(doc, property)}</span>
                  {/if}
                  {#each enumValues as value (String(value))}
                    <span class="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]"
                      >{String(value)}</span
                    >
                  {/each}
                </div>
              </td>
              <td class="px-2 py-1.5 text-xs text-muted-foreground">
                {fieldDescription(property, propertyResolved)}
              </td>
            </tr>
            {#if expandable && expanded.has(key)}
              <tr class="border-t border-border bg-muted/20">
                <td colspan="3" class="px-2 py-2">
                  {@render renderSchema(
                    property,
                    key,
                    depth + 1,
                    [...seen, refName].filter(Boolean),
                  )}
                </td>
              </tr>
            {/if}
          {/each}
          {#if typeof resolved.additionalProperties === "object" && resolved.additionalProperties}
            {@const mapSchema = resolved.additionalProperties}
            {@const key = `${prefix}.$additional`}
            <tr class="border-t border-border align-top">
              <td class="px-2 py-1.5 font-mono text-xs">*</td>
              <td class="px-2 py-1.5">
                <button
                  type="button"
                  class="flex items-center gap-1 rounded text-xs hover:text-foreground"
                  aria-expanded={expanded.has(key)}
                  onclick={() => toggle(key)}
                >
                  <ChevronRight
                    class="size-3 transition-transform {expanded.has(key) ? 'rotate-90' : ''}"
                  />
                  <span class="font-mono">map[string]{schemaTypeLabel(doc, mapSchema)}</span>
                </button>
              </td>
              <td class="px-2 py-1.5 text-xs text-muted-foreground">
                {$t("api.additionalProperties")}
              </td>
            </tr>
            {#if expanded.has(key)}
              <tr class="border-t border-border bg-muted/20">
                <td colspan="3" class="px-2 py-2">
                  {@render renderSchema(
                    mapSchema,
                    key,
                    depth + 1,
                    [...seen, refName].filter(Boolean),
                  )}
                </td>
              </tr>
            {/if}
          {/if}
        </tbody>
      </table>
    </div>
  {:else}
    <div class="flex flex-wrap items-center gap-2 text-xs">
      <span class="font-mono">{schemaTypeLabel(doc, resolved)}</span>
      {#if resolved.description}
        <span class="text-muted-foreground">{resolved.description}</span>
      {/if}
    </div>
  {/if}
{/snippet}

{@render renderSchema(schema, rootName, level, [])}
