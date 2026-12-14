<script lang="ts">
  import * as AlertDialog from "$lib/components/ui/alert-dialog/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Input } from "$lib/components/ui/input/index.js";
  import { t } from "svelte-i18n";
  import { identityStore } from "$lib/stores/identity.svelte";

  let { open }: { open: boolean } = $props();

  // Must match nicknameMaxRunes in webserver/nickname.go.
  const MAX_LENGTH = 32;

  let nickname = $state("");
  let saving = $state(false);
  let error = $state("");

  const trimmed = $derived(nickname.trim());

  async function submit() {
    if (saving || !trimmed) return;
    saving = true;
    error = "";
    try {
      await identityStore.setNickname(trimmed);
    } catch (e) {
      console.error("failed to save nickname", e);
      error = $t("me.nickname.failed");
    } finally {
      saving = false;
    }
  }
</script>

<!-- The gate cannot be dismissed: an anonymous browser keeps the default
     "Anonymous" label in occupancy listings until it picks a name. -->
<AlertDialog.Root {open}>
  <AlertDialog.Content escapeKeydownBehavior="ignore" interactOutsideBehavior="ignore" class="sm:max-w-md">
    <AlertDialog.Header>
      <AlertDialog.Title>{$t("me.nickname.title")}</AlertDialog.Title>
      <AlertDialog.Description>{$t("me.nickname.description")}</AlertDialog.Description>
    </AlertDialog.Header>

    <form
      class="space-y-3"
      onsubmit={(e) => {
        e.preventDefault();
        void submit();
      }}>
      <Input
        bind:value={nickname}
        maxlength={MAX_LENGTH}
        placeholder={$t("me.nickname.placeholder")}
        aria-label={$t("me.nickname.placeholder")}
        autocomplete="nickname"
        disabled={saving} />
      <p class="text-xs text-muted-foreground">
        {$t("me.nickname.hint", { values: { max: MAX_LENGTH } })}
      </p>
      {#if error}
        <p class="text-sm text-destructive" role="alert">{error}</p>
      {/if}
      <Button type="submit" class="w-full" disabled={saving || !trimmed}>
        {saving ? $t("me.nickname.saving") : $t("me.nickname.save")}
      </Button>
    </form>
  </AlertDialog.Content>
</AlertDialog.Root>
