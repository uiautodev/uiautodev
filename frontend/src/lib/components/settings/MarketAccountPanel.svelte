<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { CopyButton } from "$lib/components/ui/copy-button/index.js";
  import {
    cancelMarketLogin,
    getMarketAccount,
    getMarketLoginStatus,
    logoutMarketAccount,
    startMarketLogin,
  } from "$lib/api/api.js";
  import type { MarketAccount, MarketLoginStatus } from "$lib/api/schemas.js";
  import { isWailsEnv, openExternalURL } from "$lib/compat";
  import { t } from "svelte-i18n";
  import { LogIn, LogOut, RefreshCw, UserRound, Wallet } from "lucide-svelte";
  import { marketLoginEvent } from "./market-flow.js";

  let {
    token,
    sourceUrl,
    account = $bindable<MarketAccount | null>(null),
    loginRequest = 0,
    onAuthExpired,
    onChanged,
  } = $props<{
    token: string;
    sourceUrl?: string;
    account?: MarketAccount | null;
    /** Increment to start a device login (e.g. the user clicked install). */
    loginRequest?: number;
    onAuthExpired: () => void;
    onChanged?: () => void | Promise<void>;
  }>();

  let loading = $state(false);
  let busy = $state(false);
  let login = $state<MarketLoginStatus | null>(null);
  let message = $state("");
  let pollTimer: ReturnType<typeof setTimeout> | null = null;
  let pollGeneration = 0;
  // Pre-opened during the click so browsers keep the user gesture even though
  // the verification URL only arrives after an async request.
  let loginWindow: Window | null = null;

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  function errorText(e: unknown, fallbackKey: string): string {
    if (isUnauthorized(e)) {
      onAuthExpired();
      return $t("plugin.marketLoginRequired");
    }
    const responseMessage = (e as { response?: { data?: { message?: string } } })?.response
      ?.data?.message;
    return responseMessage || (e instanceof Error ? e.message : $t(fallbackKey));
  }

  function stopPolling() {
    pollGeneration += 1;
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
  }

  function openLoginWindow() {
    if (isWailsEnv() || typeof window === "undefined") return;
    try {
      const win = window.open("", "_blank");
      if (win) {
        win.opener = null;
        loginWindow = win;
      }
    } catch {
      // Popup blocked: the pending card still offers an explicit button.
    }
  }

  function navigateLoginWindow(target: string) {
    if (loginWindow) {
      try {
        loginWindow.location.href = target;
        loginWindow = null;
        return;
      } catch {
        loginWindow = null;
      }
    }
    void openExternalURL(target);
  }

  function closeLoginWindow() {
    if (!loginWindow) return;
    try {
      loginWindow.close();
    } catch {
      /* already closed */
    }
    loginWindow = null;
  }

  async function refresh(force = false) {
    if (!token) return;
    loading = true;
    message = "";
    try {
      account = await getMarketAccount(token, force);
    } catch (e) {
      message = errorText(e, "plugin.marketAccountLoadFailed");
    } finally {
      loading = false;
    }
  }

  async function schedulePoll() {
    const generation = pollGeneration;
    const seconds = Math.max(1, login?.interval ?? 2);
    pollTimer = setTimeout(() => pollOnce(generation), seconds * 1000);
  }

  async function pollOnce(generation: number) {
    if (!token || generation !== pollGeneration) return;
    try {
      const status = await getMarketLoginStatus(token);
      if (generation !== pollGeneration) return;
      login = status;
      const event = marketLoginEvent(status);
      if (event.type === "approved") {
        stopPolling();
        login = null;
        account = event.account ?? (await getMarketAccount(token));
        message = "";
        await onChanged?.();
        return;
      }
      if (event.type === "poll") {
        await schedulePoll();
        return;
      }
      stopPolling();
      login = null;
      if (event.type === "expired") {
        message = $t("plugin.marketLoginExpired");
      } else if (event.type === "error") {
        message = event.message || $t("plugin.marketLoginFailed");
      } else {
        message = "";
      }
    } catch (e) {
      if (generation !== pollGeneration) return;
      stopPolling();
      login = null;
      message = errorText(e, "plugin.marketLoginFailed");
    }
  }

  /** Begin a device login and open the approval page in the browser. */
  export async function startLogin() {
    if (!token || busy) return;
    stopPolling();
    busy = true;
    message = "";
    // Must happen synchronously before the first await to count as a gesture.
    openLoginWindow();
    try {
      const started = await startMarketLogin(token);
      login = started;
      navigateLoginWindow(
        started.verification_uri_complete || started.verification_uri || ""
      );
      await schedulePoll();
    } catch (e) {
      closeLoginWindow();
      login = null;
      message = errorText(e, "plugin.marketLoginStartFailed");
    } finally {
      busy = false;
    }
  }

  async function cancelLogin() {
    stopPolling();
    closeLoginWindow();
    login = null;
    if (!token) return;
    try {
      await cancelMarketLogin(token);
    } catch (e) {
      if (isUnauthorized(e)) onAuthExpired();
    }
  }

  async function logout() {
    if (!token || busy) return;
    busy = true;
    message = "";
    try {
      account = await logoutMarketAccount(token);
      await onChanged?.();
    } catch (e) {
      message = errorText(e, "plugin.marketAccountLogoutFailed");
    } finally {
      busy = false;
    }
  }

  async function topUp() {
    const target = sourceUrl?.replace(/\/+$/, "");
    if (target) await openExternalURL(`${target}/points`);
  }

  let lastLoginRequest = 0;
  $effect(() => {
    if (loginRequest && loginRequest !== lastLoginRequest) {
      lastLoginRequest = loginRequest;
      void startLogin();
    }
  });

  onMount(() => {
    refresh();
    return () => stopPolling();
  });

  onDestroy(() => {
    stopPolling();
    closeLoginWindow();
  });
</script>

<div class="rounded-lg border border-border bg-muted/40 p-3">
  {#if account?.logged_in}
    <div class="flex flex-wrap items-center gap-3">
      {#if account.avatar_url}
        <img
          src={account.avatar_url}
          alt=""
          class="size-9 rounded-full border border-border" />
      {:else}
        <span class="flex size-9 items-center justify-center rounded-full bg-muted">
          <UserRound class="size-5 text-muted-foreground" />
        </span>
      {/if}
      <div class="min-w-0 flex-1">
        <p class="truncate text-sm font-medium text-foreground">
          {account.name || account.login}
        </p>
        <p class="truncate text-xs text-muted-foreground">@{account.login}</p>
      </div>
      <div class="flex items-center gap-1.5 rounded-md bg-background px-2.5 py-1 text-sm">
        <Wallet class="size-4 text-muted-foreground" />
        <span class="font-medium text-foreground">{account.points}</span>
        <span class="text-xs text-muted-foreground">{$t("plugin.marketPoints")}</span>
      </div>
      <div class="flex items-center gap-1">
        <Button
          size="icon"
          variant="ghost"
          aria-label={$t("plugin.marketAccountRefresh")}
          title={$t("plugin.marketAccountRefresh")}
          disabled={loading}
          onclick={() => refresh(true)}>
          <RefreshCw class={loading ? "animate-spin" : ""} />
        </Button>
        <Button
          size="icon"
          variant="ghost"
          aria-label={$t("plugin.marketAccountLogout")}
          title={$t("plugin.marketAccountLogout")}
          disabled={busy}
          onclick={logout}>
          <LogOut />
        </Button>
      </div>
    </div>
    <div class="mt-2 flex items-center justify-between gap-2">
      <span class="text-xs text-muted-foreground">{$t("plugin.marketAccountHint")}</span>
      <Button size="sm" variant="outline" onclick={topUp}>
        <Wallet />
        {$t("plugin.marketTopUp")}
      </Button>
    </div>
  {:else if login && login.status === "pending"}
    <div class="flex flex-col gap-2">
      <p class="text-sm font-medium text-foreground">{$t("plugin.marketLoginWaiting")}</p>
      <p class="text-xs text-muted-foreground">{$t("plugin.marketLoginWaitingHint")}</p>
      <div class="flex flex-wrap items-center gap-2">
        <code class="rounded bg-background px-2 py-1 font-mono text-base tracking-wider">
          {login.user_code}
        </code>
        <CopyButton text={login.user_code ?? ""} variant="outline" size="sm">
          {$t("plugin.marketCopyCode")}
        </CopyButton>
        <Button
          size="sm"
          variant="outline"
          onclick={() => openExternalURL(login?.verification_uri_complete || login?.verification_uri || "")}>
          {$t("plugin.marketOpenBrowser")}
        </Button>
        <Button size="sm" variant="ghost" onclick={cancelLogin}>
          {$t("plugin.marketCancel")}
        </Button>
      </div>
    </div>
  {:else}
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="min-w-0">
        <p class="text-sm font-medium text-foreground">{$t("plugin.marketAccountLoggedOut")}</p>
        <p class="text-xs text-muted-foreground">{$t("plugin.marketAccountLoginHint")}</p>
      </div>
      <Button size="sm" disabled={busy} onclick={startLogin}>
        <LogIn />
        {$t("plugin.marketAccountLogin")}
      </Button>
    </div>
  {/if}
  {#if message}
    <p class="mt-2 text-sm text-destructive">{message}</p>
  {/if}
</div>
