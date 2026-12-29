<script lang="ts">
  import { onMount } from "svelte";
  import type { Snippet } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import { RefreshCw, Unplug } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import { getManagementAuthStatus, loginManagementAuth, setupManagementAuth } from "$lib/api/api.js";
  import { managementAuth } from "$lib/stores/management-auth.svelte";

  // Emulator management shares the config page's management session: the
  // children snippet renders once a token is available.
  let { children } = $props<{ children: Snippet<[string, () => void]> }>();

  let status = $state<"loading" | "locked" | "unlocked">("loading");
  let needSetup = $state(false);
  let suggestedPassword = $state("");
  let passwordInput = $state("");
  let authError = $state("");
  let submitting = $state(false);

  let token = $state(managementAuth.token);

  async function init() {
    try {
      const auth = await getManagementAuthStatus();
      if (auth.auth_required === false) {
        token = "local";
        managementAuth.token = token;
        status = "unlocked";
        return;
      }
      if (managementAuth.token) {
        token = managementAuth.token;
        status = "unlocked";
        return;
      }
      needSetup = !auth.initialized;
      if (needSetup) {
        suggestedPassword = auth.suggested_password ?? "";
        passwordInput = suggestedPassword;
      }
      status = "locked";
    } catch {
      status = "locked";
    }
  }

  function isConflict(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 409;
  }

  async function handleSubmit() {
    if (!passwordInput.trim()) {
      authError = needSetup ? $t("config.setup.errorEmpty") : "";
      return;
    }
    submitting = true;
    authError = "";
    try {
      token = needSetup ? await setupManagementAuth(passwordInput) : await loginManagementAuth(passwordInput);
      managementAuth.token = token;
      passwordInput = "";
      status = "unlocked";
    } catch (e) {
      if (isConflict(e)) {
        needSetup = false;
        authError = $t("config.errorConflict");
      } else {
        authError = e instanceof Error ? e.message : needSetup ? $t("config.errorSetupFailed") : $t("config.login.errorFailed");
      }
    } finally {
      submitting = false;
    }
  }

  async function handleRegenerate() {
    try {
      const auth = await getManagementAuthStatus();
      if (auth.initialized) {
        needSetup = false;
        return;
      }
      suggestedPassword = auth.suggested_password ?? "";
      passwordInput = suggestedPassword;
      authError = "";
    } catch (e) {
      console.error("failed to regenerate password suggestion", e);
    }
  }

  function resetAuth() {
    token = "";
    managementAuth.token = "";
    status = "locked";
    needSetup = false;
    authError = $t("config.expired");
  }

  onMount(init);
</script>

{#if status === "loading"}
  <p class="text-sm text-muted-foreground">{$t("common.loading")}</p>
{:else if status === "locked"}
  <div class="mx-auto max-w-lg">
    <Card.Root class="p-6">
      {#if needSetup}
        <Card.Header>
          <Card.Title class="flex items-center gap-2">
            <Unplug class="text-amber-500" />
            {$t("config.setup.title")}
          </Card.Title>
          <Card.Description>{$t("config.setup.desc")}</Card.Description>
        </Card.Header>
        <Card.Content class="space-y-4">
          <div>
            <label for="emulators-password" class="mb-1 block text-sm font-medium text-foreground"
              >{$t("config.passwordLabel")}</label>
            <div class="flex items-center gap-2">
              <Input
                id="emulators-password"
                type="text"
                bind:value={passwordInput}
                placeholder={$t("config.setup.passwordPlaceholder")}
                class="flex-1"
                spellcheck="false"
                autocomplete="off"
                onkeydown={(e) => e.key === "Enter" && handleSubmit()} />
              <Button
                size="icon"
                variant="outline"
                onclick={handleRegenerate}
                title={$t("config.regenerateTitle")}
                aria-label={$t("config.regenerateTitle")}>
                <RefreshCw />
              </Button>
            </div>
            {#if suggestedPassword}
              <p class="mt-1.5 text-xs text-muted-foreground">
                {$t("config.suggested")}<code class="font-mono text-foreground">{suggestedPassword}</code>
              </p>
            {/if}
          </div>
          {#if authError}
            <p class="text-sm text-destructive">{authError}</p>
          {/if}
          <Button class="w-full" onclick={handleSubmit} disabled={submitting || !passwordInput}>
            {submitting ? $t("config.saving") : $t("config.setup.submit")}
          </Button>
        </Card.Content>
      {:else}
        <Card.Header>
          <Card.Title class="flex items-center gap-2">
            <Unplug class="text-amber-500" />
            {$t("config.login.title")}
          </Card.Title>
          <Card.Description>{$t("config.login.desc")}</Card.Description>
        </Card.Header>
        <Card.Content class="space-y-4">
          <div>
            <label for="emulators-password" class="mb-1 block text-sm font-medium text-foreground"
              >{$t("config.passwordLabel")}</label>
            <Input
              id="emulators-password"
              type="password"
              bind:value={passwordInput}
              placeholder={$t("config.login.passwordPlaceholder")}
              onkeydown={(e) => e.key === "Enter" && handleSubmit()} />
          </div>
          {#if authError}
            <p class="text-sm text-destructive">{authError}</p>
          {/if}
          <Button class="w-full" onclick={handleSubmit} disabled={submitting || !passwordInput}>
            {submitting ? $t("config.verifying") : $t("config.login.submit")}
          </Button>
        </Card.Content>
      {/if}
    </Card.Root>
  </div>
{:else}
  {@render children(token, resetAuth)}
{/if}
