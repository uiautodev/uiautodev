<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import * as Select from "$lib/components/ui/select/index.js";
  import { CopyButton } from "$lib/components/ui/copy-button";
  import { KeyRound, Plus, Trash2 } from "lucide-svelte";
  import { createToken, deleteToken, listTokens } from "$lib/api/api.js";
  import { API_TOKEN_ROLES, type ApiToken, type ApiTokenRole } from "$lib/api/schemas.js";
  import { t } from "svelte-i18n";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let tokens = $state<ApiToken[]>([]);
  let loading = $state(true);
  let error = $state("");
  let name = $state("");
  let role = $state<ApiTokenRole>("user");
  let creating = $state(false);
  let deletingId = $state("");

  const canCreate = $derived(!loading && !!name.trim());

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function errorMessage(e: unknown, fallback: string): string {
    if (isUnauthorized(e)) onAuthExpired();
    const status = (e as { response?: { status?: number } })?.response?.status;
    if (status === 409) return $t("token.duplicateName");
    return e instanceof Error ? e.message : fallback;
  }

  async function load() {
    loading = true;
    error = "";
    try {
      tokens = await listTokens(token);
    } catch (e) {
      error = errorMessage(e, $t("token.loadFailed"));
    } finally {
      loading = false;
    }
  }

  async function add() {
    const trimmed = name.trim();
    if (!trimmed || !canCreate) return;
    creating = true;
    error = "";
    try {
      const created = await createToken(token, { name: trimmed, role });
      tokens = [...tokens, created];
      name = "";
    } catch (e) {
      error = errorMessage(e, $t("token.createFailed"));
    } finally {
      creating = false;
    }
  }

  async function remove(entry: ApiToken) {
    if (!confirm($t("token.deleteConfirm", { values: { name: entry.name } }))) return;
    deletingId = entry.id;
    error = "";
    try {
      await deleteToken(token, entry.id);
      tokens = tokens.filter((token) => token.id !== entry.id);
    } catch (e) {
      error = errorMessage(e, $t("token.deleteFailed"));
    } finally {
      deletingId = "";
    }
  }

  onMount(load);
</script>

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <KeyRound />
      {$t("token.title")}
    </Card.Title>
    <Card.Description>{$t("token.desc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    <div class="flex flex-col gap-2 sm:flex-row sm:items-end">
      <div class="flex-1">
        <label for="token-name" class="text-sm font-medium text-foreground block mb-1"
          >{$t("token.nameLabel")}</label>
        <Input
          id="token-name"
          bind:value={name}
          placeholder={$t("token.namePlaceholder")}
          disabled={creating}
          spellcheck="false"
          onkeydown={(e) => e.key === "Enter" && add()} />
      </div>
      <div class="w-full sm:w-48">
        <label for="token-role" class="text-sm font-medium text-foreground block mb-1"
          >{$t("token.roleLabel")}</label>
        <Select.Root type="single" value={role} onValueChange={(value) => (role = value as ApiTokenRole)}>
          <Select.Trigger id="token-role" class="w-full" disabled={creating}>
            {$t(`token.role.${role}`)}
          </Select.Trigger>
          <Select.Content>
            {#each API_TOKEN_ROLES as option (option)}
              <Select.Item value={option}>{$t(`token.role.${option}`)}</Select.Item>
            {/each}
          </Select.Content>
        </Select.Root>
      </div>
      <Button onclick={add} disabled={creating || !canCreate}>
        <Plus />
        {$t(creating ? "token.creating" : "token.create")}
      </Button>
    </div>
    <p class="text-xs text-muted-foreground">{$t(`token.roleHint.${role}`)}</p>

    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {/if}

    <div class="rounded-md border border-border">
      <div class="flex items-center justify-between border-b border-border px-3 py-2">
        <span class="text-sm font-medium">{$t("token.count", { values: { count: tokens.length } })}</span>
      </div>
      {#if loading}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("token.loading")}</p>
      {:else if tokens.length === 0}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("token.empty")}</p>
      {:else}
        <ul class="divide-y divide-border">
          {#each tokens as entry (entry.id)}
            <li class="flex flex-col gap-2 px-3 py-3 sm:flex-row sm:items-center">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="truncate text-sm font-medium text-foreground">{entry.name}</span>
                  <span
                    class="rounded-full border border-border px-2 py-0.5 text-xs text-muted-foreground">
                    {$t(`token.role.${entry.role}`)}
                  </span>
                </div>
                <code class="mt-1 block truncate font-mono text-xs text-muted-foreground">{entry.token}</code>
              </div>
              <div class="flex shrink-0 items-center gap-2">
                <CopyButton text={entry.token} title={$t("token.copy")} aria-label={$t("token.copy")} />
                <Button
                  variant="outline"
                  size="icon"
                  onclick={() => remove(entry)}
                  disabled={deletingId === entry.id}
                  title={$t("token.delete")}
                  aria-label={$t("token.delete")}>
                  <Trash2 />
                </Button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    <p class="text-xs text-muted-foreground">{$t("token.usageHint")}</p>
  </Card.Content>
</Card.Root>
