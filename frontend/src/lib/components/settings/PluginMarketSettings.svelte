<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import * as InputGroup from "$lib/components/ui/input-group/index.js";
  import { Coins, ExternalLink, Search, Store, Wallet } from "lucide-svelte";
  import {
    listMarketPlugins,
    installMarketPlugin,
    getMarketSource,
    getMarketAccount,
  } from "$lib/api/api.js";
  import type { MarketAccount, MarketItem, MarketSource } from "$lib/api/schemas.js";
  import { openExternalURL } from "$lib/compat";
  import { t } from "svelte-i18n";
  import MarketAccountPanel from "./MarketAccountPanel.svelte";
  import { classifyMarketInstallError, planMarketInstall } from "./market-flow.js";

  let { token, onAuthExpired, onInstalled } = $props<{
    token: string;
    onAuthExpired: () => void;
    onInstalled?: () => void | Promise<void>;
  }>();

  let marketSource = $state<MarketSource | null>(null);
  let account = $state<MarketAccount | null>(null);
  let loginRequest = $state(0);
  let showTopUp = $state(false);

  let marketItems = $state<MarketItem[]>([]);
  let marketLoading = $state(false);
  let marketError = $state("");
  let marketQuery = $state("");
  let marketPage = $state(1);
  let marketTotal = $state(0);
  let installingId = $state("");
  const marketPageSize = 20;
  const marketTotalPages = $derived(Math.max(1, Math.ceil(marketTotal / marketPageSize)));

  function isUnauthorized(e: unknown): boolean {
    return (e as { response?: { status?: number } })?.response?.status === 401;
  }

  // The backend or the market service being unreachable (network error or 5xx)
  // is surfaced as a generic maintenance message instead of a raw error.
  function isServerError(e: unknown): boolean {
    const status = (e as { response?: { status?: number } })?.response?.status;
    return status === undefined || status >= 500;
  }

  function marketErrorText(e: unknown, fallbackKey: string): string {
    if (isServerError(e)) return $t("plugin.marketUnavailable");
    const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message;
    return message || (e instanceof Error ? e.message : $t(fallbackKey));
  }

  async function loadMarketSource() {
    if (!token) return;
    try {
      marketSource = await getMarketSource(token);
    } catch (e) {
      console.error("failed to load market source", e);
      if (isUnauthorized(e)) onAuthExpired();
    }
  }

  async function openOfficialMarket() {
    if (!marketSource) return;
    await openExternalURL(marketSource.default_url);
  }

  async function openTopUp() {
    const source = (marketSource?.url || marketSource?.default_url)?.replace(/\/+$/, "");
    if (source) await openExternalURL(`${source}/points`);
  }

  async function loadMarket() {
    if (!token) return;
    marketLoading = true;
    marketError = "";
    showTopUp = false;
    try {
      const res = await listMarketPlugins(token, {
        q: marketQuery || undefined,
        page: marketPage,
        page_size: marketPageSize,
      });
      marketItems = res.items ?? [];
      marketTotal = res.total ?? 0;
      if (account?.logged_in && res.balance !== undefined) {
        account = { ...account, points: res.balance };
      }
    } catch (e) {
      marketError = marketErrorText(e, "plugin.marketLoadFailed");
      if (isUnauthorized(e)) onAuthExpired();
    } finally {
      marketLoading = false;
    }
  }

  async function refreshAccount() {
    if (!token) return;
    try {
      account = await getMarketAccount(token);
    } catch (e) {
      if (isUnauthorized(e)) onAuthExpired();
    }
  }

  async function handleMarketInstall(item: MarketItem) {
    // Free plugins stay anonymous: the backend only asks for a login when the
    // plugin is paid, and its 428/402 answers drive the prompts below.
    const plan = planMarketInstall(item, account);
    if (plan.type === "login") {
      marketError = $t("plugin.marketLoginRequired");
      loginRequest += 1;
      return;
    }
    if (plan.type === "insufficient") {
      marketError = $t("plugin.marketPointsInsufficient", {
        values: { required: plan.required, balance: plan.balance },
      });
      showTopUp = true;
      return;
    }

    installingId = item.id;
    marketError = "";
    showTopUp = false;
    try {
      await installMarketPlugin(token, item.id);
      await onInstalled?.();
      await refreshAccount();
      await loadMarket();
    } catch (e) {
      const failure = classifyMarketInstallError(e);
      if (failure.type === "authExpired") {
        onAuthExpired();
      } else if (failure.type === "loginRequired") {
        marketError = $t("plugin.marketLoginRequired");
        loginRequest += 1;
      } else if (failure.type === "insufficient") {
        marketError =
          failure.required !== undefined && failure.balance !== undefined
            ? $t("plugin.marketPointsInsufficient", {
                values: { required: failure.required, balance: failure.balance },
              })
            : $t("plugin.marketPointsInsufficientNoBalance");
        showTopUp = true;
      } else {
        marketError = marketErrorText(e, "plugin.marketInstallFailed");
      }
    } finally {
      installingId = "";
    }
  }

  async function handleMarketSearch() {
    marketPage = 1;
    await loadMarket();
  }

  async function changeMarketPage(delta: number) {
    const next = marketPage + delta;
    if (next < 1 || next > marketTotalPages) return;
    marketPage = next;
    await loadMarket();
  }

  async function handleAccountChanged() {
    await loadMarket();
  }

  onMount(() => {
    loadMarketSource();
    refreshAccount();
    loadMarket();
  });
</script>

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <button
        type="button"
        class="flex items-center gap-2 rounded-sm text-left outline-hidden transition-colors hover:text-primary focus-visible:ring-[3px] focus-visible:ring-ring/50"
        title={$t("plugin.marketOfficialLink")}
        aria-label={$t("plugin.marketOfficialLink")}
        onclick={openOfficialMarket}>
        <Store />
        {$t("plugin.marketTitle")}
        <ExternalLink class="size-4 text-muted-foreground" />
      </button>
    </Card.Title>
    <Card.Description>{$t("plugin.marketDesc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    <MarketAccountPanel
      {token}
      sourceUrl={marketSource?.url}
      bind:account
      {loginRequest}
      {onAuthExpired}
      onChanged={handleAccountChanged} />

    <InputGroup.Root>
      <InputGroup.Input
        type="search"
        bind:value={marketQuery}
        placeholder={$t("plugin.marketSearchPlaceholder")}
        onkeydown={(e) => e.key === "Enter" && handleMarketSearch()} />
      <InputGroup.Addon align="inline-end">
        <InputGroup.Button
          size="icon-sm"
          onclick={handleMarketSearch}
          aria-label={$t("plugin.marketSearchPlaceholder")}>
          <Search />
        </InputGroup.Button>
      </InputGroup.Addon>
    </InputGroup.Root>

    {#if marketLoading && marketItems.length === 0}
      <p class="text-sm text-muted-foreground py-4 text-center">{$t("plugin.marketLoading")}</p>
    {:else if marketItems.length === 0}
      <p class="text-sm text-muted-foreground py-4 text-center">{$t("plugin.marketEmpty")}</p>
    {:else}
      <ul class="divide-y divide-border">
        {#each marketItems as item (item.id)}
          <li class="py-3 flex items-start gap-3">
            <div class="flex-1 min-w-0">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="font-medium text-foreground">{item.name}</span>
                <span class="rounded bg-muted px-1.5 py-px text-xs font-medium">v{item.latest_version}</span>
                {#if item.official}
                  <span
                    class="rounded bg-muted text-muted-foreground px-1.5 py-px text-xs font-medium"
                    title={$t("plugin.marketSignedHint")}>{$t("plugin.marketSigned")}</span>
                {/if}
                {#if item.author}
                  <span class="text-xs text-muted-foreground">{item.author}</span>
                {/if}
                {#if (item.price_points ?? 0) > 0}
                  <span
                    class="flex items-center gap-0.5 rounded bg-muted px-1.5 py-px text-xs font-medium text-foreground"
                    title={$t("plugin.marketPriceHint")}>
                    <Coins class="size-3" />
                    {#if item.owned}
                      {$t("plugin.marketOwned")}
                    {:else}
                      {$t("plugin.marketPrice", { values: { points: item.price_points } })}
                    {/if}
                  </span>
                {:else}
                  <span class="rounded bg-muted px-1.5 py-px text-xs font-medium text-muted-foreground">
                    {$t("plugin.marketFree")}
                  </span>
                {/if}
                {#if item.update_available}
                  <span class="rounded bg-amber-500/15 text-amber-600 px-1.5 py-px text-xs font-medium">
                    {$t("plugin.marketUpdate")}
                  </span>
                {/if}
              </div>
              {#if item.description}
                <p class="text-sm text-muted-foreground mt-0.5">{item.description}</p>
              {/if}
              <p class="text-xs text-muted-foreground mt-0.5">
                <code class="font-mono">{item.id}</code>
                {#if item.installed_version}
                  · {$t("plugin.marketInstalled")} v{item.installed_version}
                {/if}
              </p>
            </div>
            <div class="shrink-0">
              <Button
                size="sm"
                variant={item.update_available ? "default" : "outline"}
                disabled={installingId === item.id || (item.installed && !item.update_available)}
                onclick={() => handleMarketInstall(item)}>
                {#if installingId === item.id}
                  {$t("plugin.marketInstalling")}
                {:else if item.installed && !item.update_available}
                  {$t("plugin.marketInstalled")}
                {:else if item.update_available}
                  {$t("plugin.marketUpdate")}
                {:else}
                  {$t("plugin.marketInstall")}
                {/if}
              </Button>
            </div>
          </li>
        {/each}
      </ul>
      {#if marketTotalPages > 1}
        <div class="flex items-center justify-center gap-3 pt-2">
          <Button size="sm" variant="outline" disabled={marketPage <= 1} onclick={() => changeMarketPage(-1)}>
            {$t("plugin.marketPrev")}
          </Button>
          <span class="text-xs text-muted-foreground">
            {$t("plugin.marketPage", { values: { page: marketPage, total: marketTotalPages } })}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={marketPage >= marketTotalPages}
            onclick={() => changeMarketPage(1)}>
            {$t("plugin.marketNext")}
          </Button>
        </div>
      {/if}
    {/if}
    {#if marketError}
      <div class="flex flex-wrap items-center gap-2">
        <p class="text-sm text-destructive">{marketError}</p>
        {#if showTopUp}
          <Button size="sm" variant="outline" onclick={openTopUp}>
            <Wallet />
            {$t("plugin.marketTopUp")}
          </Button>
        {/if}
      </div>
    {/if}
  </Card.Content>
</Card.Root>
