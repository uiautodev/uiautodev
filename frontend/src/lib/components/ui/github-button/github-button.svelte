<script lang="ts">
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Tooltip from "$lib/components/ui/tooltip/index.js";
  import GithubIcon from "$lib/components/icons/github.svelte";
  import { openExternalURL } from "$lib/compat";
  import { t } from "svelte-i18n";

  const repositoryURL = "https://github.com/uiautodev/uiautodev";
  const githubLabel = $derived($t("common.github"));
</script>

<Tooltip.Root>
  <Tooltip.Trigger>
    {#snippet child({ props })}
      <Button
        {...props}
        onclick={() => openExternalURL(repositoryURL)}
        variant="ghost"
        size="icon"
        aria-label={githubLabel}>
        <GithubIcon />
      </Button>
    {/snippet}
  </Tooltip.Trigger>
  <Tooltip.Content side="bottom">
    <p>{githubLabel}</p>
  </Tooltip.Content>
</Tooltip.Root>
