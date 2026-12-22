<script lang="ts">
  import { onMount } from "svelte";
  import { Check, ChevronDown } from "lucide-svelte";
  import { t, locale } from "svelte-i18n";
  import { getDeviceLanguage, setDeviceLanguage } from "$lib/api/api";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Popover from "$lib/components/ui/popover/index.js";
  import * as Command from "$lib/components/ui/command/index.js";
  import { DEVICE_LANGUAGES } from "../language-support";

  const { deviceId, platform = "", deviceType = "", ...restProps } = $props();

  let open = $state(false);
  let query = $state("");
  let selected = $state("");
  let current = $state("");
  let currentUnavailable = $state(false);
  let applying = $state(false);
  let error = $state("");
  let status = $state("");
  let readGeneration = 0;

  $effect(() => {
    if (!open) query = "";
  });

  const selectedOption = $derived(DEVICE_LANGUAGES.find((item) => item.code === selected));
  const selectedLabel = $derived(selectedOption ? $t(selectedOption.labelKey) : "");
  const filteredLanguages = $derived.by(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return DEVICE_LANGUAGES;
    return DEVICE_LANGUAGES.filter((item) => {
      const label = $t(item.labelKey).toLowerCase();
      return item.code.toLowerCase().includes(keyword) || label.includes(keyword);
    });
  });
  const currentLabel = $derived.by(() => {
    if (!current) return "";
    const option = DEVICE_LANGUAGES.find((item) => item.code.toLowerCase() === current.toLowerCase());
    if (option) return $t(option.labelKey);
    try {
      return new Intl.DisplayNames([$locale ?? "zh-CN"], { type: "language" }).of(current) ?? current;
    } catch {
      return current;
    }
  });

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  function choose(code: string) {
    selected = code;
    query = "";
    open = false;
  }

  async function applyLanguage() {
    if (!deviceId || !selected || applying) return;
    const target = selected;
    applying = true;
    error = "";
    status = "";
    try {
      await setDeviceLanguage(deviceId, target);
      readGeneration += 1;
      current = target;
      currentUnavailable = false;
      status = $t("device.language.success");
    } catch (err) {
      error = $t("device.language.failed", { values: { error: errorMessage(err) } });
    } finally {
      applying = false;
    }
  }

  onMount(() => {
    const generation = ++readGeneration;
    void (async () => {
      try {
        const language = await getDeviceLanguage(deviceId);
        if (generation === readGeneration) current = language;
      } catch {
        if (generation === readGeneration) currentUnavailable = true;
      }
    })();
    return () => {
      readGeneration += 1;
    };
  });
</script>

<Card.Root {...restProps}>
  <Card.Header>
    <Card.Title>{$t("device.language.title")}</Card.Title>
    <Card.Description>{$t("device.language.description")}</Card.Description>
  </Card.Header>
  <Card.Content class="flex flex-col gap-3">
    <p class="text-sm text-foreground">
      {#if current}
        {$t("device.language.current", { values: { name: currentLabel, code: current } })}
      {:else if currentUnavailable}
        {$t("device.language.currentUnavailable")}
      {:else}
        {$t("device.language.loading")}
      {/if}
    </p>
    <div class="flex flex-col gap-1.5">
      <label class="text-sm font-medium text-foreground" for="device-language-select">
        {$t("device.language.label")}
      </label>
      <div class="flex items-center gap-2">
        <Popover.Root bind:open>
          <Popover.Trigger>
            {#snippet child({ props })}
              <Button
                {...props}
                id="device-language-select"
                variant="outline"
                role="combobox"
                aria-expanded={open}
                aria-label={$t("device.language.label")}
                class="h-9 min-w-0 flex-1 justify-between px-3 font-normal">
                {#if selectedOption}
                  <span class="min-w-0 truncate text-foreground">
                    {selectedLabel}
                    <span class="text-muted-foreground">· {selectedOption.code}</span>
                  </span>
                {:else}
                  <span class="min-w-0 truncate text-muted-foreground">{$t("device.language.placeholder")}</span>
                {/if}
                <ChevronDown class="size-4 shrink-0 opacity-50" />
              </Button>
            {/snippet}
          </Popover.Trigger>
          <Popover.Content
            side="bottom"
            align="start"
            sideOffset={4}
            class="w-(--bits-floating-anchor-width) max-w-(--bits-floating-available-width) p-0">
            <Command.Root shouldFilter={false}>
              <Command.Input
                bind:value={query}
                placeholder={$t("device.language.search")}
                aria-label={$t("device.language.search")} />
              <Command.List>
                <Command.Empty>{$t("device.language.empty")}</Command.Empty>
                <Command.Group>
                  {#each filteredLanguages as option (option.code)}
                    <Command.Item value={option.code} onSelect={() => choose(option.code)}>
                      <span class="min-w-0 flex-1 truncate">{$t(option.labelKey)}</span>
                      <span class="font-mono text-xs text-muted-foreground">{option.code}</span>
                      {#if selected === option.code}
                        <Check class="size-4 shrink-0" />
                      {/if}
                    </Command.Item>
                  {/each}
                </Command.Group>
              </Command.List>
            </Command.Root>
          </Popover.Content>
        </Popover.Root>
        <Button class="shrink-0" onclick={applyLanguage} disabled={!selected || applying}>
          {applying ? $t("device.language.applying") : $t("device.language.apply")}
        </Button>
      </div>
    </div>
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if status}
      <p class="text-sm text-muted-foreground">{status}</p>
    {/if}
  </Card.Content>
</Card.Root>
