<script lang="ts">
  import { onDestroy } from "svelte";
  import { t } from "svelte-i18n";
  import Input from "$lib/components/ui/input/input.svelte";
  import { Textarea } from "$lib/components/ui/textarea/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { CopyButton } from "$lib/components/ui/copy-button/index.js";
  import * as AlertDialog from "$lib/components/ui/alert-dialog/index.js";
  import { sendDocsRequest, type APIRequestResult } from "$lib/api/api.js";
  import { managementAuth } from "$lib/stores/management-auth.svelte";
  import type { APIDocEndpoint, APIDocParam } from "$lib/api/schemas.js";

  let { endpoint }: { endpoint: APIDocEndpoint } = $props();

  const params = $derived(endpoint.params ?? []);
  const pathParams = $derived(params.filter((param) => param.in === "path"));
  const queryParams = $derived(params.filter((param) => param.in === "query"));
  const headerParams = $derived(params.filter((param) => param.in === "header"));
  const hasJSONBody = $derived(!!endpoint.body && endpoint.body.content_type === "application/json");
  const supportsBody = $derived(endpoint.method !== "GET" && endpoint.method !== "HEAD");

  function initialValue(param: APIDocParam): string {
    const value = param.example ?? param.default ?? param.enum?.[0] ?? "";
    return typeof value === "string" ? value : String(value);
  }

  function initialValues(): Record<string, string> {
    const values: Record<string, string> = {};
    for (const param of params) {
      values[param.name] = initialValue(param);
    }
    return values;
  }

  let values = $state<Record<string, string>>(initialValues());
  let bodyText = $state(endpoint.body?.example !== undefined ? JSON.stringify(endpoint.body.example, null, 2) : "");
  let sending = $state(false);
  let confirmOpen = $state(false);
  let error = $state("");
  let result = $state<APIRequestResult>();
  let controller: AbortController | undefined;

  const prettyBody = $derived.by(() => {
    if (!result) return "";
    try {
      return JSON.stringify(JSON.parse(result.body), null, 2);
    } catch {
      return result.body;
    }
  });

  const statusClass = $derived(
    result && result.status >= 200 && result.status < 300
      ? "text-emerald-600 dark:text-emerald-400"
      : "text-rose-600 dark:text-rose-400",
  );

  function buildPath(): string {
    let path = endpoint.path;
    for (const param of pathParams) {
      const value = values[param.name]?.trim() ?? "";
      if (!value) {
        throw new Error($t("docs.tryIt.missingParam", { values: { name: param.name } }));
      }
      path = path.replace(`{${param.name}}`, encodeURIComponent(value));
    }
    return path;
  }

  function buildQuery(): Record<string, string> {
    const query: Record<string, string> = {};
    for (const param of queryParams) {
      const value = values[param.name]?.trim() ?? "";
      if (value) query[param.name] = value;
    }
    return query;
  }

  function buildHeaders(): Record<string, string> {
    const headers: Record<string, string> = {};
    for (const param of headerParams) {
      const value = values[param.name]?.trim() ?? "";
      if (value) headers[param.name] = value;
    }
    if (endpoint.auth === "management" && managementAuth.token) {
      headers.Authorization = `Bearer ${managementAuth.token}`;
    }
    return headers;
  }

  function cancel() {
    controller?.abort();
  }

  onDestroy(() => controller?.abort());

  async function execute() {
    error = "";
    result = undefined;
    controller = new AbortController();
    try {
      const path = buildPath();
      const query = buildQuery();
      const headers = buildHeaders();
      let body: string | undefined;
      if (hasJSONBody && supportsBody) {
        body = bodyText.trim();
        if (body) {
          JSON.parse(body);
        }
      }
      sending = true;
      result = await sendDocsRequest({ method: endpoint.method, path, query, headers, body }, controller.signal);
    } catch (cause) {
      const aborted = cause instanceof DOMException && cause.name === "AbortError";
      error = aborted ? $t("docs.tryIt.cancelled") : cause instanceof Error ? cause.message : String(cause);
    } finally {
      sending = false;
      controller = undefined;
    }
  }

  function request() {
    if (endpoint.method === "GET" || endpoint.method === "HEAD") {
      void execute();
    } else {
      confirmOpen = true;
    }
  }
</script>

<div class="mt-3 rounded-lg border border-border bg-muted/30 p-3">
  <p class="mb-3 text-xs text-muted-foreground">{$t("docs.tryIt.hint")}</p>

  {#if params.length > 0}
    <div class="mb-3 grid gap-2 sm:grid-cols-2">
      {#each params as param (param.in + param.name)}
        <label class="flex flex-col gap-1 text-xs">
          <span class="font-mono text-foreground">
            {param.name}
            {#if param.required}<span class="text-rose-500">*</span>{/if}
            <span class="text-muted-foreground">({param.in})</span>
          </span>
          <Input
            bind:value={values[param.name]}
            placeholder={param.enum?.join(" | ") ?? param.type}
            class="h-8 font-mono text-xs" />
        </label>
      {/each}
    </div>
  {/if}

  {#if hasJSONBody && supportsBody}
    <div class="mb-3 flex flex-col gap-1">
      <span class="text-xs text-muted-foreground">{$t("docs.requestBody")} (JSON)</span>
      <Textarea bind:value={bodyText} rows={8} class="font-mono text-xs" />
    </div>
  {/if}

  <div class="flex items-center gap-2">
    <Button size="sm" onclick={request} disabled={sending}>
      {sending ? $t("docs.tryIt.sending") : $t("docs.tryIt.send")}
    </Button>
    {#if sending}
      <Button size="sm" variant="outline" onclick={cancel}>{$t("docs.tryIt.cancel")}</Button>
    {/if}
    {#if !managementAuth.token && endpoint.auth === "management"}
      <span class="text-xs text-amber-600 dark:text-amber-400">{$t("docs.tryIt.noToken")}</span>
    {/if}
  </div>

  {#if error}
    <p
      class="mt-3 rounded border border-rose-300 bg-rose-50 px-2 py-1 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
      {error}
    </p>
  {/if}

  {#if result}
    <div class="mt-3">
      <div class="mb-1 flex items-center gap-2 text-xs">
        <span class="font-mono font-semibold {statusClass}">
          {result.status}
          {result.statusText}
        </span>
        <span class="text-muted-foreground">{result.durationMs}ms</span>
        <span class="ml-auto"><CopyButton text={prettyBody} size="icon" class="size-6" /></span>
      </div>
      <pre
        class="max-h-80 overflow-auto rounded bg-background p-2 font-mono text-xs whitespace-pre-wrap break-all">{prettyBody}</pre>
    </div>
  {/if}
</div>

<AlertDialog.Root bind:open={confirmOpen}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>{$t("docs.tryIt.confirmTitle")}</AlertDialog.Title>
      <AlertDialog.Description>{$t("docs.tryIt.confirmDesc")}</AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel>{$t("common.cancel")}</AlertDialog.Cancel>
      <AlertDialog.Action
        onclick={() => {
          confirmOpen = false;
          void execute();
        }}>{$t("docs.tryIt.send")}</AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
