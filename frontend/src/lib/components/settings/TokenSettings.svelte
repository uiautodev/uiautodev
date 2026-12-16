<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import * as Select from "$lib/components/ui/select/index.js";
  import { CopyButton } from "$lib/components/ui/copy-button";
  import UserAvatar from "$lib/components/UserAvatar.svelte";
  import { KeyRound, Plus, RotateCcw, Search, Trash2, Users } from "lucide-svelte";
  import {
    createToken,
    deleteToken,
    listTokens,
    listUsers,
    resetToken,
    resetUserToken,
    updateTokenRole,
    updateUserRole,
  } from "$lib/api/api.js";
  import {
    API_TOKEN_ROLES,
    type ApiToken,
    type ApiTokenRole,
    type UserRecord,
  } from "$lib/api/schemas.js";
  import { t } from "svelte-i18n";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let users = $state<UserRecord[]>([]);
  let usersLoading = $state(true);
  let usersError = $state("");
  let userQuery = $state("");
  let updatingUserId = $state("");
  let resettingUserId = $state("");

  let tokens = $state<ApiToken[]>([]);
  let loading = $state(true);
  let error = $state("");
  let name = $state("");
  let role = $state<ApiTokenRole>("user");
  let creating = $state(false);
  let deletingId = $state("");
  let updatingTokenId = $state("");
  let resettingTokenId = $state("");

  const canCreate = $derived(!loading && !!name.trim());
  const filteredUsers = $derived.by(() => {
    const needle = userQuery.trim().toLowerCase();
    if (!needle) return users;
    return users.filter((entry) =>
      [entry.id, entry.name, entry.email ?? ""].some((value) => value.toLowerCase().includes(needle)),
    );
  });

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function errorMessage(e: unknown, fallback: string): string {
    if (isUnauthorized(e)) onAuthExpired();
    const status = (e as { response?: { status?: number } })?.response?.status;
    if (status === 409) return $t("token.duplicateName");
    return e instanceof Error ? e.message : fallback;
  }

  async function loadUsers() {
    usersLoading = true;
    usersError = "";
    try {
      users = await listUsers(token);
    } catch (e) {
      usersError = errorMessage(e, $t("token.usersLoadFailed"));
    } finally {
      usersLoading = false;
    }
  }

  async function loadTokens() {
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

  async function changeTokenRole(entry: ApiToken, next: ApiTokenRole) {
    if (entry.role === next) return;
    updatingTokenId = entry.id;
    error = "";
    try {
      const updated = await updateTokenRole(token, entry.id, next);
      tokens = tokens.map((item) => (item.id === entry.id ? updated : item));
    } catch (e) {
      error = errorMessage(e, $t("token.roleUpdateFailed"));
    } finally {
      updatingTokenId = "";
    }
  }

  async function resetEntry(entry: ApiToken) {
    if (!confirm($t("token.resetConfirm", { values: { name: entry.name } }))) return;
    resettingTokenId = entry.id;
    error = "";
    try {
      const updated = await resetToken(token, entry.id);
      tokens = tokens.map((item) => (item.id === entry.id ? updated : item));
    } catch (e) {
      error = errorMessage(e, $t("token.resetFailed"));
    } finally {
      resettingTokenId = "";
    }
  }

  async function changeUserRole(entry: UserRecord, next: ApiTokenRole) {
    if (entry.role === next) return;
    updatingUserId = entry.id;
    usersError = "";
    try {
      const updated = await updateUserRole(token, entry.id, next);
      users = users.map((item) => (item.id === entry.id ? updated : item));
    } catch (e) {
      usersError = errorMessage(e, $t("token.roleUpdateFailed"));
    } finally {
      updatingUserId = "";
    }
  }

  async function resetUser(entry: UserRecord) {
    if (!confirm($t("token.resetConfirm", { values: { name: entry.name || entry.id } }))) return;
    resettingUserId = entry.id;
    usersError = "";
    try {
      const updated = await resetUserToken(token, entry.id);
      users = users.map((item) => (item.id === entry.id ? updated : item));
    } catch (e) {
      usersError = errorMessage(e, $t("token.resetFailed"));
    } finally {
      resettingUserId = "";
    }
  }

  onMount(() => {
    void loadUsers();
    void loadTokens();
  });
</script>

<div class="space-y-4">
<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <Users />
      {$t("token.usersTitle")}
    </Card.Title>
    <Card.Description>{$t("token.usersDesc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    {#if usersError}
      <p class="text-sm text-destructive">{usersError}</p>
    {/if}

    <div class="relative">
      <Search
        class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        id="user-search"
        class="pl-9"
        bind:value={userQuery}
        placeholder={$t("token.searchUsers")}
        aria-label={$t("token.searchUsers")}
        spellcheck="false" />
    </div>

    <div class="rounded-md border border-border">
      <div class="flex items-center justify-between border-b border-border px-3 py-2">
        <span class="text-sm font-medium">{$t("token.userCount", { values: { count: filteredUsers.length } })}</span>
      </div>
      {#if usersLoading}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("token.loading")}</p>
      {:else if users.length === 0}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("token.usersEmpty")}</p>
      {:else if filteredUsers.length === 0}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("token.usersNoMatch")}</p>
      {:else}
        <ul class="divide-y divide-border">
          {#each filteredUsers as entry (entry.id)}
            <li class="flex flex-col gap-2 px-3 py-3 lg:flex-row lg:items-center">
              <div class="flex min-w-0 flex-1 items-center gap-2.5">
                <UserAvatar id={entry.id} name={entry.name} avatarUrl={entry.avatar_url} size={28} />
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="truncate text-sm font-medium text-foreground">{entry.name || entry.id}</span>
                    {#if entry.email}
                      <span class="truncate text-xs text-muted-foreground">{entry.email}</span>
                    {/if}
                  </div>
                  <div class="mt-0.5 flex min-w-0 items-center gap-1.5">
                    <code class="block truncate font-mono text-xs text-muted-foreground">{entry.token}</code>
                    <CopyButton
                      text={entry.token}
                      title={$t("token.copy")}
                      aria-label={$t("token.copy")}
                      class="size-6 shrink-0" />
                  </div>
                </div>
              </div>
              <div class="flex shrink-0 flex-wrap items-center gap-2">
                <Select.Root
                  type="single"
                  value={entry.role}
                  onValueChange={(value) => changeUserRole(entry, value as ApiTokenRole)}>
                  <Select.Trigger
                    class="w-32"
                    aria-label={$t("token.roleLabel")}
                    disabled={updatingUserId === entry.id}>
                    {$t(`token.role.${entry.role}`)}
                  </Select.Trigger>
                  <Select.Content>
                    {#each API_TOKEN_ROLES as option (option)}
                      <Select.Item value={option}>{$t(`token.role.${option}`)}</Select.Item>
                    {/each}
                  </Select.Content>
                </Select.Root>
                <Button
                  variant="outline"
                  size="icon"
                  onclick={() => resetUser(entry)}
                  disabled={resettingUserId === entry.id}
                  title={$t("token.reset")}
                  aria-label={$t("token.reset")}>
                  <RotateCcw />
                </Button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
    <p class="text-xs text-muted-foreground">{$t("token.usersHint")}</p>
  </Card.Content>
</Card.Root>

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
                </div>
                <div class="mt-1 flex min-w-0 items-center gap-1.5">
                  <code class="block truncate font-mono text-xs text-muted-foreground">{entry.token}</code>
                  <CopyButton
                    text={entry.token}
                    title={$t("token.copy")}
                    aria-label={$t("token.copy")}
                    class="size-6 shrink-0" />
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-2">
                <Select.Root
                  type="single"
                  value={entry.role}
                  onValueChange={(value) => changeTokenRole(entry, value as ApiTokenRole)}>
                  <Select.Trigger
                    class="w-32"
                    aria-label={$t("token.roleLabel")}
                    disabled={updatingTokenId === entry.id}>
                    {$t(`token.role.${entry.role}`)}
                  </Select.Trigger>
                  <Select.Content>
                    {#each API_TOKEN_ROLES as option (option)}
                      <Select.Item value={option}>{$t(`token.role.${option}`)}</Select.Item>
                    {/each}
                  </Select.Content>
                </Select.Root>
                <Button
                  variant="outline"
                  size="icon"
                  onclick={() => resetEntry(entry)}
                  disabled={resettingTokenId === entry.id}
                  title={$t("token.reset")}
                  aria-label={$t("token.reset")}>
                  <RotateCcw />
                </Button>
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
</div>
