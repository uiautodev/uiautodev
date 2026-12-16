<script lang="ts">
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Popover from "$lib/components/ui/popover/index.js";
  import { Camera, Copy, LogOut } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import UserAvatar from "$lib/components/UserAvatar.svelte";
  import AvatarDialog from "$lib/components/AvatarDialog.svelte";
  import { isWailsEnv } from "$lib/compat.js";
  import { identityStore } from "$lib/stores/identity.svelte";
  import { resolveSignoutURL } from "$lib/utils/signout";
  import { copyText } from "$lib/utils/clipboard";
  import { alertStore } from "$lib/stores/alert.svelte";

  let { compact = false }: { compact?: boolean } = $props();

  // The desktop app is a single-user client: there is nobody to switch or sign
  // out of, so the account menu and its /me request make no sense there.
  const desktop = isWailsEnv();

  let menuOpen = $state(false);
  let avatarOpen = $state(false);

  const me = $derived(identityStore.me);
  const displayName = $derived.by(() => {
    if (!me) return "";
    if (me.anonymous) return `${me.name} · ${me.id.slice(-4)}`;
    return me.name;
  });
  const sourceLabel = $derived.by(() => {
    if (!me) return "";
    return $t(`me.authSource.${me.auth_source}`);
  });

  function openAvatarDialog() {
    menuOpen = false;
    avatarOpen = true;
  }

  function signOut() {
    menuOpen = false;
    window.location.href = resolveSignoutURL(me?.signout_url);
  }

  async function copyToken() {
    if (!me?.token) return;
    const status = await copyText(me.token);
    if (status === "success") {
      alertStore.success($t("me.tokenCopied"));
    } else {
      alertStore.error($t("me.copyTokenFailed"));
    }
    menuOpen = false;
  }

  onMount(() => {
    if (desktop) return;
    void identityStore.ensure();
  });
</script>

{#if !desktop && me}
  <Popover.Root bind:open={menuOpen}>
    <Popover.Trigger>
      {#snippet child({ props })}
        <button
          {...props}
          type="button"
          class="flex items-center gap-2 rounded-md px-1.5 py-1 hover:bg-muted transition-colors"
          title={displayName}>
          <UserAvatar id={me.id} name={me.name} avatarUrl={me.avatar_url} size={compact ? 22 : 26} />
          {#if !compact}
            <span class="hidden sm:inline max-w-32 truncate text-sm text-foreground">{displayName}</span>
          {/if}
        </button>
      {/snippet}
    </Popover.Trigger>
    <Popover.Content align="end" class="w-64 p-3">
      <div class="flex items-center gap-2">
        <UserAvatar id={me.id} name={me.name} avatarUrl={me.avatar_url} size={36} />
        <div class="min-w-0">
          <p class="truncate text-sm font-medium text-foreground">{displayName}</p>
          <p class="truncate text-xs text-muted-foreground">{me.email || sourceLabel}</p>
        </div>
      </div>
      <div class="mt-3 flex flex-col gap-1 border-t border-border pt-2">
        <Button variant="ghost" size="sm" class="w-full justify-start" onclick={openAvatarDialog}>
          <Camera class="mr-1 size-4" />
          {$t("me.avatar.change")}
        </Button>
        {#if !me.anonymous}
          {#if me.token}
            <Button variant="ghost" size="sm" class="w-full justify-start" onclick={copyToken}>
              <Copy class="size-4 mr-1" />
              {$t("me.copyToken")}
            </Button>
          {/if}
          <Button variant="ghost" size="sm" class="w-full justify-start" onclick={signOut}>
            <LogOut class="mr-1 size-4" />
            {$t("me.signOut")}
          </Button>
        {/if}
      </div>
    </Popover.Content>
  </Popover.Root>
  <AvatarDialog bind:open={avatarOpen} />
{/if}
