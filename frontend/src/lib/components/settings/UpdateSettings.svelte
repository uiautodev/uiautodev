<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as AlertDialog from "$lib/components/ui/alert-dialog/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import Spinner from "$lib/components/ui/spinner/spinner.svelte";
  import { ArrowUpCircle, Download, ExternalLink, Power, RefreshCw } from "lucide-svelte";
  import { openExternalURL } from "$lib/compat";
  import { t } from "svelte-i18n";
  import { updateStore } from "$lib/stores/update.svelte";

  let { token }: { token: string } = $props();

  // The server cannot install in place; this page is the stable download entry.
  const DOWNLOAD_URL = "https://get.uiauto.dev/download";

  let info = $derived(updateStore.info);
  let releases = $derived(updateStore.releases);
  let checking = $derived(updateStore.checking);
  let starting = $derived(updateStore.installing);
  let percent = $derived(updateStore.percent);
  let error = $derived(updateStore.error);
  let quitting = $derived(updateStore.quitting);
  let quitRequested = $derived(updateStore.quitRequested);
  let restarting = $derived(updateStore.restarting);
  let releaseURL = $derived(info?.release_url ?? "");
  let quitOpen = $state(false);

  async function confirmQuit() {
    await updateStore.quit(token);
    if (updateStore.quitRequested) quitOpen = false;
  }

  onMount(async () => {
    // An update may already be running when the native menu started it.
    if (await updateStore.resume()) return;
    await updateStore.check();
  });
</script>

<Card.Root>
  <Card.Header>
    <Card.Title class="flex items-center gap-2">
      <ArrowUpCircle class="text-primary" />
      {$t("config.update.title")}
    </Card.Title>
    <Card.Description>{$t("config.update.desc")}</Card.Description>
  </Card.Header>
  <Card.Content class="space-y-4">
    <div class="flex items-center gap-3">
      <span class="text-sm text-muted-foreground">{$t("config.update.currentVersion")}</span>
      <span class="rounded bg-muted px-1.5 py-px font-mono text-xs">v{info?.current ?? "..."}</span>
      {#if info?.available}
        <span class="text-muted-foreground">→</span>
        <span class="rounded bg-primary/10 px-1.5 py-px font-mono text-xs text-primary">v{info.latest}</span>
      {/if}
      <Button
        variant="outline"
        size="sm"
        class="ml-auto"
        onclick={() => updateStore.check()}
        disabled={checking || starting || restarting}>
        {#if checking}
          <Spinner />
        {:else}
          <RefreshCw />
        {/if}
        {$t("config.update.check")}
      </Button>
    </div>

    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {/if}

    {#if starting}
      <div class="space-y-2">
        <div class="h-2 w-full overflow-hidden rounded-full bg-muted">
          <div class="h-full rounded-full bg-primary transition-all" style={`width:${percent}%`}></div>
        </div>
        <p class="text-sm text-muted-foreground">{Math.round(percent)}%</p>
      </div>
    {:else if info}
      {#if info.available}
        <div class="space-y-3">
          {#if info.desktop}
            <div class="flex flex-wrap items-center gap-2">
              <Button onclick={() => updateStore.install()} disabled={starting}>
                <Download />
                {$t("config.update.install")}
              </Button>
              {#if releaseURL}
                <Button variant="ghost" size="sm" onclick={() => openExternalURL(releaseURL)}>
                  <ExternalLink />
                  {$t("config.update.releaseNotes")}
                </Button>
              {/if}
            </div>
          {:else}
            <p class="text-sm text-muted-foreground">{$t("config.update.serverHint")}</p>
            <div class="flex flex-wrap items-center gap-2">
              <Button onclick={() => openExternalURL(DOWNLOAD_URL)}>
                <ExternalLink />
                {$t("config.update.openRelease")}
              </Button>
              <Button
                variant="outline"
                onclick={() => (quitOpen = true)}
                disabled={quitting || quitRequested}>
                {#if quitting}
                  <Spinner />
                {:else}
                  <Power />
                {/if}
                {$t("config.update.quitAndRestart")}
              </Button>
              {#if releaseURL}
                <Button variant="ghost" size="sm" onclick={() => openExternalURL(releaseURL)}>
                  <ExternalLink />
                  {$t("config.update.releaseNotes")}
                </Button>
              {/if}
            </div>
            {#if restarting}
              <p class="flex items-center gap-2 text-sm text-muted-foreground" role="status">
                <Spinner />
                {$t("config.update.serverRestarting")}
              </p>
            {:else if quitRequested}
              <p class="text-sm text-muted-foreground">{$t("config.update.quitRequested")}</p>
            {/if}
          {/if}

          {#if releases.length > 1}
            <div
              class="max-h-64 space-y-3 overflow-auto rounded-md border border-border bg-muted p-3"
              aria-label={$t("config.update.releaseNotes")}>
              {#each releases as release (release.version)}
                <section class="space-y-1">
                  <h3 class="font-mono text-xs font-semibold text-foreground">v{release.version}</h3>
                  {#if release.notes}
                    <pre class="whitespace-pre-wrap font-mono text-xs text-foreground">{release.notes}</pre>
                  {/if}
                </section>
              {/each}
            </div>
          {:else if info.notes}
            <pre
              class="max-h-48 overflow-auto whitespace-pre-wrap rounded-md border border-border bg-muted p-3 text-xs text-foreground">{info.notes}</pre>
          {/if}
        </div>
      {:else}
        <p class="text-sm text-muted-foreground">
          {info.dev ? $t("config.update.devBuild") : $t("config.update.upToDate")}
        </p>
      {/if}
    {/if}
  </Card.Content>

  <AlertDialog.Root bind:open={quitOpen}>
    <AlertDialog.Content>
      <AlertDialog.Header>
        <AlertDialog.Title>{$t("config.update.quitTitle")}</AlertDialog.Title>
        <AlertDialog.Description>{$t("config.update.quitDesc")}</AlertDialog.Description>
      </AlertDialog.Header>
      <AlertDialog.Footer>
        <AlertDialog.Cancel>{$t("common.cancel")}</AlertDialog.Cancel>
        <Button variant="destructive" onclick={confirmQuit} disabled={quitting}>
          {#if quitting}
            <Spinner />
          {/if}
          {$t("config.update.quitConfirm")}
        </Button>
      </AlertDialog.Footer>
    </AlertDialog.Content>
  </AlertDialog.Root>
</Card.Root>
