<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as AlertDialog from "$lib/components/ui/alert-dialog/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import * as Select from "$lib/components/ui/select/index.js";
  import { Switch } from "$lib/components/ui/switch";
  import { CopyButton } from "$lib/components/ui/copy-button";
  import { ArrowUpCircle, Check, Network, Pencil, Plus, RefreshCw, Trash2 } from "lucide-svelte";
  import {
    baseURL,
    createClusterSlave,
    deleteClusterSlave,
    listClusterSlaves,
    rotateClusterSlaveToken,
    updateClusterSlave,
    upgradeClusterSlave,
  } from "$lib/api/api.js";
  import type {
    ClusterSlave,
    ClusterSlaveDirectConfig,
    ClusterSlaveMode,
    ClusterSlaveTokenResult,
  } from "$lib/api/schemas.js";
  import { isWailsEnv } from "$lib/compat.js";
  import { relativeOnlineParts } from "$lib/utils/relative-time.js";
  import { t } from "svelte-i18n";
  import {
    buildClusterEditUpdates,
    canSaveClusterEdit,
    clusterNameExists,
    type ClusterEditState,
  } from "./cluster-edit.js";

  let { token, onAuthExpired } = $props<{
    token: string;
    onAuthExpired: () => void;
  }>();

  let slaves = $state<ClusterSlave[]>([]);
  let loading = $state(true);
  let refreshing = $state(false);
  let refreshDone = $state(false);
  let refreshDoneTimer: ReturnType<typeof setTimeout> | undefined;
  let error = $state("");
  let name = $state("");
  // The desktop app listens on localhost only, so remote slaves cannot dial it;
  // only direct mode (master dials the slave) is usable there.
  const desktop = isWailsEnv();
  let mode = $state<ClusterSlaveMode>(desktop ? "direct" : "push");
  let url = $state("");
  let useBasicAuth = $state(false);
  let apiToken = $state("");
  let username = $state("");
  let password = $state("");
  let insecureTls = $state(false);
  let creating = $state(false);
  let created = $state<ClusterSlaveTokenResult | null>(null);
  let directSetup = $state<{ url: string; username: string; password: string } | null>(null);
  let tokenDialogOpen = $state(false);
  let busyId = $state("");
  let notice = $state("");

  let editOpen = $state(false);
  let editSlave = $state<ClusterSlave | null>(null);
  let editName = $state("");
  let editUrl = $state("");
  let editUseBasicAuth = $state(false);
  let editToken = $state("");
  let editUsername = $state("");
  let editPassword = $state("");
  let editInsecureTls = $state(false);
  let editError = $state("");
  let savingEdit = $state(false);

  // The desktop app is served from the Wails asset origin, so the master URL
  // slaves should dial is the API origin (baseURL), not window.location.origin.
  const masterOrigin = baseURL || (typeof window !== "undefined" ? window.location.origin : "");

  const hasBasicAuth = $derived(!!username.trim() && !!password.trim());
  const canAdd = $derived(
    !loading &&
      !!name.trim() &&
      (mode === "push" || (!!url.trim() && (useBasicAuth ? hasBasicAuth : !!apiToken.trim()))),
  );
  const editState = $derived<ClusterEditState>({
    name: editName,
    url: editUrl,
    useBasicAuth: editUseBasicAuth,
    token: editToken,
    username: editUsername,
    password: editPassword,
    insecureTls: editInsecureTls,
  });
  const editHasDuplicateName = $derived(
    !!editSlave && editName.trim() !== "" && clusterNameExists(editSlave.id, editName, slaves),
  );
  const canSaveEdit = $derived(canSaveClusterEdit(editSlave, editState, slaves));

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function errorMessage(e: unknown, fallback: string): string {
    if (isUnauthorized(e)) onAuthExpired();
    return e instanceof Error ? e.message : fallback;
  }

  async function runSlaveAction(
    slave: ClusterSlave,
    fallbackKey: string,
    action: () => Promise<void>,
  ): Promise<void> {
    busyId = slave.id;
    error = "";
    notice = "";
    try {
      await action();
    } catch (e) {
      error = errorMessage(e, $t(fallbackKey));
    } finally {
      busyId = "";
    }
  }

  async function load(silent = false): Promise<boolean> {
    if (!silent && slaves.length === 0) loading = true;
    error = "";
    try {
      slaves = await listClusterSlaves(token);
      return true;
    } catch (e) {
      error = errorMessage(e, $t("cluster.loadFailed"));
      return false;
    } finally {
      loading = false;
    }
  }

  async function refresh() {
    if (refreshing) return;
    refreshing = true;
    const ok = await load(true);
    refreshing = false;
    if (!ok) return;
    refreshDone = true;
    if (refreshDoneTimer) clearTimeout(refreshDoneTimer);
    refreshDoneTimer = setTimeout(() => (refreshDone = false), 1500);
  }

  async function upgrade(slave: ClusterSlave) {
    if (!confirm($t("cluster.upgradeConfirm", { values: { name: slave.name } }))) return;
    await runSlaveAction(slave, "cluster.upgradeFailed", async () => {
      await upgradeClusterSlave(token, slave.id);
      notice = $t("cluster.upgradeRequested", { values: { name: slave.name } });
      await load(true);
    });
  }

  async function add() {
    const trimmed = name.trim();
    if (!trimmed) return;
    if (mode === "direct" && (!url.trim() || (useBasicAuth ? !hasBasicAuth : !apiToken.trim()))) {
      error = $t("cluster.directFieldsRequired");
      return;
    }
    if (!canAdd) return;
    if (slaves.some((slave) => slave.name.toLowerCase() === trimmed.toLowerCase())) {
      error = $t("cluster.duplicateName");
      return;
    }
    creating = true;
    error = "";
    try {
      const direct: ClusterSlaveDirectConfig = useBasicAuth
        ? {
            url: url.trim(),
            username: username.trim(),
            password,
            insecure_tls: insecureTls,
          }
        : {
            url: url.trim(),
            token: apiToken.trim(),
            insecure_tls: insecureTls,
          };
      const result =
        mode === "direct"
          ? await createClusterSlave(token, {
              name: trimmed,
              mode: "direct",
              direct,
            })
          : await createClusterSlave(token, { name: trimmed, mode: "push" });
      created = result;
      directSetup =
        mode === "direct"
          ? useBasicAuth
            ? { url: url.trim(), username: username.trim(), password }
            : { url: url.trim(), username: "", password: "" }
          : null;
      tokenDialogOpen = true;
      name = "";
      url = "";
      useBasicAuth = false;
      apiToken = "";
      username = "";
      password = "";
      insecureTls = false;
      await load();
    } catch (e) {
      error = errorMessage(e, $t("cluster.addFailed"));
    } finally {
      creating = false;
    }
  }

  async function rotate(slave: ClusterSlave) {
    if (!confirm($t("cluster.rotateConfirm", { values: { name: slave.name } }))) return;
    await runSlaveAction(slave, "cluster.rotateFailed", async () => {
      created = await rotateClusterSlaveToken(token, slave.id);
      directSetup = null;
      tokenDialogOpen = true;
      await load();
    });
  }

  async function remove(slave: ClusterSlave) {
    if (!confirm($t("cluster.deleteConfirm", { values: { name: slave.name } }))) return;
    await runSlaveAction(slave, "cluster.deleteFailed", async () => {
      await deleteClusterSlave(token, slave.id);
      await load();
    });
  }

  async function setEnabled(slave: ClusterSlave, enabled: boolean) {
    if (slave.disabled === !enabled) return;
    await runSlaveAction(slave, "cluster.updateFailed", async () => {
      await updateClusterSlave(token, slave.id, { disabled: !enabled });
      await load(true);
    });
  }

  async function setIncludeNested(slave: ClusterSlave, includeNested: boolean) {
    if (!!slave.include_nested === includeNested) return;
    await runSlaveAction(slave, "cluster.updateFailed", async () => {
      await updateClusterSlave(token, slave.id, { include_nested: includeNested });
      await load(true);
    });
  }

  function openEdit(slave: ClusterSlave) {
    editSlave = slave;
    editName = slave.name;
    editUrl = slave.url ?? "";
    editUseBasicAuth = slave.mode === "direct" ? !slave.has_token : false;
    editToken = "";
    editUsername = slave.username ?? "";
    editPassword = "";
    editInsecureTls = slave.insecure_tls === true;
    editError = "";
    error = "";
    editOpen = true;
  }

  async function saveEdit() {
    if (!editSlave) return;
    const result = buildClusterEditUpdates(editSlave, editState, slaves);
    if (!result.ok) {
      editError = $t(result.errorKey);
      return;
    }
    savingEdit = true;
    editError = "";
    notice = "";
    try {
      await updateClusterSlave(token, editSlave.id, result.updates);
      editOpen = false;
      await load(true);
    } catch (e) {
      editError = errorMessage(e, $t("cluster.updateFailed"));
    } finally {
      savingEdit = false;
    }
  }

  function commandFor(result: ClusterSlaveTokenResult): string {
    if (result.slave.mode === "direct") {
      const usernameValue = directSetup?.username || result.slave.username || "";
      const passwordValue = directSetup?.password || "";
      if (!usernameValue) {
        return `uiautodev-server -addr 0.0.0.0:33299`;
      }
      return `uiautodev-server -addr 0.0.0.0:33299 -auth ${usernameValue}:${passwordValue}`;
    }
    return `npx uiautodev run -master-url ${masterOrigin} -token ${result.token ?? ""}`;
  }

  function relativeLastSeen(value: string): string {
    const parts = relativeOnlineParts(value);
    if (!parts) return "—";
    switch (parts.unit) {
      case "never":
        return $t("cluster.neverOnline");
      case "now":
        return $t("cluster.lastSeenJustNow");
      case "minutes":
        return $t("cluster.lastSeenMinutes", { values: { count: parts.count } });
      case "hours":
        return $t("cluster.lastSeenHours", { values: { count: parts.count } });
      case "days":
        return $t("cluster.lastSeenDays", { values: { count: parts.count } });
      case "months":
        return $t("cluster.lastSeenMonths", { values: { count: parts.count } });
      case "years":
        return $t("cluster.lastSeenYears", { values: { count: parts.count } });
    }
  }

  onMount(() => {
    load();
    const timer = setInterval(() => load(true), 5000);
    return () => {
      clearInterval(timer);
      if (refreshDoneTimer) clearTimeout(refreshDoneTimer);
    };
  });
</script>

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <Network />
      {$t("cluster.title")}
    </Card.Title>
    <Card.Description>{$t("cluster.desc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    <div class="flex flex-col gap-3">
      <div class="flex flex-col gap-2 sm:flex-row sm:items-end">
        <div class="flex-1">
          <label for="cluster-name" class="text-sm font-medium text-foreground block mb-1"
            >{$t("cluster.nameLabel")}</label>
          <Input id="cluster-name" bind:value={name} placeholder={$t("cluster.namePlaceholder")} disabled={creating} />
        </div>
        <div class="w-full sm:w-48">
          <label for="cluster-mode" class="text-sm font-medium text-foreground block mb-1"
            >{$t("cluster.modeLabel")}</label>
          {#if desktop}
            <div
              id="cluster-mode"
              class="rounded-md border border-border px-3 py-2 text-sm text-muted-foreground"
              title={$t("cluster.modeDesktopHint")}>
              {$t("cluster.modeDirect")}
            </div>
          {:else}
            <Select.Root type="single" value={mode} onValueChange={(value) => (mode = value as ClusterSlaveMode)}>
              <Select.Trigger id="cluster-mode" class="w-full" disabled={creating}>
                {$t(mode === "direct" ? "cluster.modeDirect" : "cluster.modePush")}
              </Select.Trigger>
              <Select.Content>
                <Select.Item value="push">{$t("cluster.modePush")}</Select.Item>
                <Select.Item value="direct">{$t("cluster.modeDirect")}</Select.Item>
              </Select.Content>
            </Select.Root>
          {/if}
        </div>
      </div>

      {#if mode === "direct"}
        <div class="grid gap-2">
          <div>
            <label for="cluster-url" class="text-sm font-medium text-foreground block mb-1"
              >{$t("cluster.urlLabel")}</label>
            <Input
              id="cluster-url"
              bind:value={url}
              placeholder={$t("cluster.urlPlaceholder")}
              disabled={creating}
              spellcheck="false" />
          </div>
          <div class="flex items-center justify-between gap-2">
            <span class="text-sm font-medium text-foreground">{$t("cluster.authMethodLabel")}</span>
            <label class="flex items-center gap-2 text-sm text-foreground">
              <Switch
                checked={useBasicAuth}
                disabled={creating}
                aria-label={$t("cluster.useBasicAuth")}
                onCheckedChange={(checked) => (useBasicAuth = checked)} />
              {$t("cluster.useBasicAuth")}
            </label>
          </div>
          <p class="text-xs text-muted-foreground">{$t("cluster.credentialsOptionalHint")}</p>
          {#if useBasicAuth}
            <div class="grid gap-2 sm:grid-cols-2">
              <div>
                <label for="cluster-username" class="text-sm font-medium text-foreground block mb-1"
                  >{$t("cluster.usernameLabel")}</label>
                <Input id="cluster-username" bind:value={username} disabled={creating} autocomplete="username" />
              </div>
              <div>
                <label for="cluster-password" class="text-sm font-medium text-foreground block mb-1"
                  >{$t("cluster.passwordLabel")}</label>
                <Input
                  id="cluster-password"
                  type="password"
                  bind:value={password}
                  disabled={creating}
                  autocomplete="new-password" />
              </div>
            </div>
          {:else}
            <div>
              <label for="cluster-token" class="text-sm font-medium text-foreground block mb-1"
                >{$t("cluster.apiTokenLabel")}</label>
              <Input
                id="cluster-token"
                type="password"
                bind:value={apiToken}
                placeholder={$t("cluster.apiTokenPlaceholder")}
                disabled={creating}
                autocomplete="off"
                spellcheck="false" />
              <p class="mt-1 text-xs text-muted-foreground">{$t("cluster.apiTokenHint")}</p>
            </div>
          {/if}
          <label class="flex items-center gap-2 text-sm text-foreground">
            <input type="checkbox" bind:checked={insecureTls} class="size-4 accent-primary" />
            {$t("cluster.insecureTLS")}
          </label>
          <p class="text-xs text-muted-foreground">{$t("cluster.httpWarning")}</p>
        </div>
      {/if}

      <div class="flex flex-wrap items-center gap-2">
        <Button onclick={add} disabled={creating || !canAdd}>
          <Plus />
          {$t(mode === "direct" ? "cluster.addDirect" : "cluster.add")}
        </Button>
      </div>
    </div>

    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if notice}
      <p class="text-sm text-muted-foreground" role="status">{notice}</p>
    {/if}

    <div class="rounded-md border border-border">
      <div class="flex items-center justify-between border-b border-border px-3 py-2">
        <span class="text-sm font-medium">{$t("cluster.slaveCount", { values: { count: slaves.length } })}</span>
        <Button variant="ghost" size="sm" onclick={refresh} disabled={refreshing || loading}>
          {#if refreshDone}
            <Check class="size-4" />
          {:else}
            <RefreshCw class="size-4 {refreshing ? 'animate-spin' : ''}" />
          {/if}
        </Button>
      </div>
      {#if loading}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("cluster.loading")}</p>
      {:else if slaves.length === 0}
        <p class="px-3 py-6 text-center text-sm text-muted-foreground">{$t("cluster.empty")}</p>
      {:else}
        <ul class="divide-y divide-border">
          {#each slaves as slave (slave.id)}
            <li class="flex flex-col gap-2 px-3 py-3 sm:flex-row sm:items-center">
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2">
                  <span
                    class="size-2 rounded-full {slave.disabled
                      ? 'bg-amber-500'
                      : slave.online
                        ? 'bg-green-500'
                        : 'bg-slate-400'}"
                    aria-hidden="true"></span>
                  <span class="truncate text-sm font-medium text-foreground">{slave.name}</span>
                  <span class="text-xs text-muted-foreground">
                    {slave.disabled
                      ? $t("cluster.disabled")
                      : slave.online
                        ? $t("cluster.online")
                        : $t("cluster.offline")}
                  </span>
                  <Switch
                    checked={!slave.disabled}
                    disabled={busyId === slave.id}
                    title={$t(slave.disabled ? "cluster.enable" : "cluster.disable")}
                    aria-label={$t(slave.disabled ? "cluster.enable" : "cluster.disable")}
                    onCheckedChange={(enabled) => setEnabled(slave, enabled)} />
                </div>
                <div class="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                  <span class="font-mono">{slave.id}</span>
                  <span>{$t(slave.mode === "direct" ? "cluster.modeDirect" : "cluster.modePush")}</span>
                  {#if slave.ip && !slave.url}<span class="font-mono">{$t("cluster.ipLabel")}: {slave.ip}</span>{/if}
                  {#if slave.url}<span class="max-w-full truncate">{slave.url}</span>{/if}
                  {#if slave.version}<span>v{slave.version}</span>{/if}
                  <span>{$t("cluster.devices", { values: { count: slave.device_count } })}</span>
                  <span>{relativeLastSeen(slave.last_seen)}</span>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <label class="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <Switch
                    checked={!!slave.include_nested}
                    disabled={busyId === slave.id}
                    title={$t("cluster.includeNestedHint")}
                    aria-label={$t("cluster.includeNested")}
                    onCheckedChange={(includeNested) => setIncludeNested(slave, includeNested)} />
                  {$t("cluster.includeNested")}
                </label>
                <Button variant="outline" size="sm" onclick={() => openEdit(slave)} disabled={busyId === slave.id}>
                  <Pencil />
                  {$t("cluster.edit")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  onclick={() => upgrade(slave)}
                  disabled={busyId === slave.id || !slave.online || slave.disabled}>
                  <ArrowUpCircle />
                  {$t("cluster.upgrade")}
                </Button>
                {#if slave.mode !== "direct"}
                  <Button variant="outline" size="sm" onclick={() => rotate(slave)} disabled={busyId === slave.id}>
                    <RefreshCw />
                    {$t("cluster.rotate")}
                  </Button>
                {/if}
                <Button
                  variant="outline"
                  size="icon"
                  onclick={() => remove(slave)}
                  disabled={busyId === slave.id}
                  title={$t("cluster.delete")}
                  aria-label={$t("cluster.delete")}>
                  <Trash2 />
                </Button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    <AlertDialog.Root
      bind:open={tokenDialogOpen}
      onOpenChange={(open) => {
        if (!open) {
          created = null;
          directSetup = null;
        }
      }}>
      <AlertDialog.Content>
        <AlertDialog.Header>
          <AlertDialog.Title>
            {$t(created?.slave.mode === "direct" ? "cluster.directSetupTitle" : "cluster.tokenTitle")}
          </AlertDialog.Title>
          <AlertDialog.Description>
            {$t(created?.slave.mode === "direct" ? "cluster.directSetupHint" : "cluster.tokenHint")}
          </AlertDialog.Description>
        </AlertDialog.Header>
        {#if created}
          {#if created.slave.mode === "direct"}
            <div class="flex flex-col gap-2">
              <div class="flex items-center gap-2">
                <code class="min-w-0 flex-1 break-all rounded bg-muted px-2 py-1 font-mono text-xs"
                  >{commandFor(created)}</code>
                <CopyButton text={commandFor(created)} />
              </div>
              <p class="text-xs text-muted-foreground">
                {$t("cluster.directSetupUrlHint", { values: { url: created.slave.url ?? "" } })}
              </p>
            </div>
          {:else}
            <div class="flex flex-col gap-2">
              <div class="flex items-center gap-2">
                <code class="min-w-0 flex-1 break-all rounded bg-muted px-2 py-1 font-mono text-xs"
                  >{created.token ?? ""}</code>
                <CopyButton text={created.token ?? ""} />
              </div>
              <div class="flex items-center gap-2">
                <code class="min-w-0 flex-1 break-all rounded bg-muted px-2 py-1 font-mono text-xs"
                  >{commandFor(created)}</code>
                <CopyButton text={commandFor(created)} />
              </div>
            </div>
          {/if}
        {/if}
        <AlertDialog.Footer>
          <AlertDialog.Cancel>{$t("cluster.close")}</AlertDialog.Cancel>
        </AlertDialog.Footer>
      </AlertDialog.Content>
    </AlertDialog.Root>

    <AlertDialog.Root
      bind:open={editOpen}
      onOpenChange={(open) => {
        if (!open) {
          editToken = "";
          editPassword = "";
          editError = "";
        }
      }}>
      <AlertDialog.Content>
        <AlertDialog.Header>
          <AlertDialog.Title>{$t("cluster.editTitle")}</AlertDialog.Title>
          <AlertDialog.Description>
            {$t(editSlave?.mode === "direct" ? "cluster.editDirectDesc" : "cluster.editPushDesc")}
          </AlertDialog.Description>
        </AlertDialog.Header>
        <div class="flex flex-col gap-3">
          <div>
            <label for="cluster-edit-name" class="text-sm font-medium text-foreground block mb-1"
              >{$t("cluster.nameLabel")}</label>
            <Input id="cluster-edit-name" bind:value={editName} placeholder={$t("cluster.namePlaceholder")} />
          </div>
          {#if editSlave?.mode === "direct"}
            <div>
              <label for="cluster-edit-url" class="text-sm font-medium text-foreground block mb-1"
                >{$t("cluster.urlLabel")}</label>
              <Input id="cluster-edit-url" bind:value={editUrl} spellcheck="false" />
            </div>
            <div class="flex items-center justify-between gap-2">
              <span class="text-sm font-medium text-foreground">{$t("cluster.authMethodLabel")}</span>
              <label class="flex items-center gap-2 text-sm text-foreground">
                <Switch
                  checked={editUseBasicAuth}
                  aria-label={$t("cluster.useBasicAuth")}
                  onCheckedChange={(checked) => (editUseBasicAuth = checked)} />
                {$t("cluster.useBasicAuth")}
              </label>
            </div>
            {#if editUseBasicAuth}
              <div class="grid gap-3 sm:grid-cols-2">
                <div>
                  <label for="cluster-edit-username" class="text-sm font-medium text-foreground block mb-1"
                    >{$t("cluster.usernameLabel")}</label>
                  <Input id="cluster-edit-username" bind:value={editUsername} autocomplete="username" />
                </div>
                <div>
                  <label for="cluster-edit-password" class="text-sm font-medium text-foreground block mb-1"
                    >{$t("cluster.passwordLabel")}</label>
                  <Input
                    id="cluster-edit-password"
                    type="password"
                    bind:value={editPassword}
                    placeholder={$t("cluster.passwordKeepHint")}
                    autocomplete="new-password" />
                </div>
              </div>
            {:else}
              <div>
                <label for="cluster-edit-token" class="text-sm font-medium text-foreground block mb-1"
                  >{$t("cluster.apiTokenLabel")}</label>
                <Input
                  id="cluster-edit-token"
                  type="password"
                  bind:value={editToken}
                  placeholder={editSlave?.has_token
                    ? $t("cluster.apiTokenKeepHint")
                    : $t("cluster.apiTokenPlaceholder")}
                  autocomplete="off"
                  spellcheck="false" />
              </div>
            {/if}
            <label class="flex items-center gap-2 text-sm text-foreground">
              <input type="checkbox" bind:checked={editInsecureTls} class="size-4 accent-primary" />
              {$t("cluster.insecureTLS")}
            </label>
          {/if}
          {#if editError}
            <p class="text-sm text-destructive" role="alert">{editError}</p>
          {:else if editHasDuplicateName}
            <p class="text-sm text-destructive" role="alert">{$t("cluster.duplicateName")}</p>
          {/if}
        </div>
        <AlertDialog.Footer>
          <AlertDialog.Cancel>{$t("cluster.cancel")}</AlertDialog.Cancel>
          <Button onclick={saveEdit} disabled={savingEdit || !canSaveEdit}>
            {$t("cluster.save")}
          </Button>
        </AlertDialog.Footer>
      </AlertDialog.Content>
    </AlertDialog.Root>
  </Card.Content>
</Card.Root>
