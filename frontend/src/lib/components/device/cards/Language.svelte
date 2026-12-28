<script lang="ts">
  import { onMount, tick } from "svelte";
  import { Check, ChevronDown, Search } from "lucide-svelte";
  import { t, locale } from "svelte-i18n";
  import { getDeviceLanguage, setDeviceLanguage } from "$lib/api/api";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Input } from "$lib/components/ui/input/index.js";
  import * as Popover from "$lib/components/ui/popover/index.js";
  import { cn } from "$lib/utils.js";
  import { DEVICE_LANGUAGES } from "../language-support";

  const { deviceId, platform = "", deviceType = "", ...restProps } = $props();

  const uid = $props.id();
  const listId = `${uid}-languages`;
  const inputId = `${uid}-select`;
  const optionId = (index: number) => `${listId}-option-${index}`;

  let open = $state(false);
  let query = $state("");
  let highlighted = $state(0);
  let inputEl = $state<HTMLInputElement | null>(null);
  let listEl = $state<HTMLElement | null>(null);
  let selected = $state("");
  let current = $state("");
  let currentUnavailable = $state(false);
  let applying = $state(false);
  let error = $state("");
  let status = $state("");
  let readGeneration = 0;

  // The input is the combobox trigger: closed it shows the selection, open it
  // doubles as the search box so the list never covers what the user typed.
  let displayValue = $derived.by(() => {
    if (open) return query;
    const option = DEVICE_LANGUAGES.find((item) => item.code === selected);
    return option ? `${$t(option.labelKey)} · ${option.code}` : "";
  });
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

  $effect(() => {
    if (!open) {
      query = "";
      highlighted = 0;
    }
  });

  $effect(() => {
    if (highlighted >= filteredLanguages.length) highlighted = 0;
  });

  // Opening the list starts on the applied language, or on the language the
  // device reports when nothing was picked yet.
  $effect(() => {
    if (!open || query) return;
    const start = selected || current;
    const index = filteredLanguages.findIndex((item) => item.code === start);
    if (index >= 0) highlighted = index;
  });

  $effect(() => {
    if (!open || !listEl) return;
    listEl.querySelector<HTMLElement>(`[data-index="${highlighted}"]`)?.scrollIntoView({ block: "nearest" });
  });

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  // Closed input shows "label · code"; selecting it lets the next keystroke
  // start a fresh search instead of appending to that label. The popover
  // restores focus to its trigger while closing, so retry once the next frame
  // is painted.
  function focusInput() {
    void tick().then(() => {
      inputEl?.focus();
      inputEl?.select();
      requestAnimationFrame(() => {
        if (inputEl && document.activeElement !== inputEl) {
          inputEl.focus();
        }
      });
    });
  }

  function choose(code: string) {
    // Options select on click, not pointerdown: on touch a drag that starts on
    // an option must scroll the list instead of picking its first item.
    selected = code;
    query = "";
    open = false;
    highlighted = 0;
    focusInput();
  }

  function handleKeydown(event: KeyboardEvent) {
    // Let the IME finish composing before Enter selects an option.
    if (event.isComposing || event.keyCode === 229) return;
    switch (event.key) {
      case "ArrowDown": {
        event.preventDefault();
        if (!open) {
          open = true;
          return;
        }
        if (filteredLanguages.length === 0) return;
        highlighted = (highlighted + 1) % filteredLanguages.length;
        return;
      }
      case "ArrowUp": {
        event.preventDefault();
        if (!open) {
          open = true;
          return;
        }
        if (filteredLanguages.length === 0) return;
        highlighted = (highlighted - 1 + filteredLanguages.length) % filteredLanguages.length;
        return;
      }
      case "Enter": {
        if (!open) return;
        const option = filteredLanguages[highlighted] ?? filteredLanguages[0];
        if (!option) return;
        event.preventDefault();
        choose(option.code);
        return;
      }
      case "Escape": {
        if (!open) return;
        event.preventDefault();
        open = false;
        focusInput();
        return;
      }
      case "Tab": {
        open = false;
      }
    }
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
      <label class="text-sm font-medium text-foreground" for={inputId}>
        {$t("device.language.label")}
      </label>
      <div class="flex items-center gap-2">
        <Popover.Root bind:open>
          <Popover.Trigger>
            {#snippet child({ props })}
              <div class="relative min-w-0 flex-1">
                <Search
                  class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  {...props}
                  bind:ref={inputEl}
                  id={inputId}
                  type="text"
                  role="combobox"
                  aria-haspopup="listbox"
                  aria-autocomplete="list"
                  aria-expanded={open}
                  aria-controls={open ? listId : undefined}
                  aria-activedescendant={open && filteredLanguages.length > 0 ? optionId(highlighted) : undefined}
                  aria-label={$t("device.language.label")}
                  value={displayValue}
                  placeholder={open ? $t("device.language.search") : $t("device.language.placeholder")}
                  class="h-9 pr-8 pl-8 font-normal"
                  autocomplete="off"
                  spellcheck={false}
                  onfocus={(event) => event.currentTarget.select()}
                  oninput={(event) => {
                    query = event.currentTarget.value;
                    highlighted = 0;
                    if (!open) open = true;
                  }}
                  onclick={() => {
                    // Keep the popover open while the caret is inside the input.
                    if (!open) open = true;
                  }}
                  onkeydown={handleKeydown} />
                <ChevronDown
                  class="pointer-events-none absolute top-1/2 right-2.5 size-4 -translate-y-1/2 opacity-50" />
              </div>
            {/snippet}
          </Popover.Trigger>
          <Popover.Content
            side="bottom"
            align="start"
            sideOffset={4}
            role="presentation"
            onOpenAutoFocus={(event) => event.preventDefault()}
            class="w-(--bits-floating-anchor-width) max-w-(--bits-floating-available-width) p-0">
            <div class="max-h-72 overflow-y-auto p-1" bind:this={listEl}>
              <div role="listbox" id={listId} aria-label={$t("device.language.label")}>
                {#if filteredLanguages.length === 0}
                  <p class="py-6 text-center text-sm text-muted-foreground">{$t("device.language.empty")}</p>
                {/if}
                {#each filteredLanguages as option, index (option.code)}
                  <div
                    id={optionId(index)}
                    data-index={index}
                    role="option"
                    tabindex={-1}
                    aria-selected={selected === option.code}
                    class={cn(
                      "flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 text-sm select-none",
                      highlighted === index && "bg-accent text-accent-foreground",
                    )}
                    onclick={() => choose(option.code)}
                    onkeydown={(event) => {
                      if (event.key !== "Enter" && event.key !== " ") return;
                      event.preventDefault();
                      choose(option.code);
                    }}
                    onpointermove={() => (highlighted = index)}>
                    <span class="min-w-0 flex-1 truncate">{$t(option.labelKey)}</span>
                    <span class="font-mono text-xs text-muted-foreground">{option.code}</span>
                    {#if selected === option.code}
                      <Check class="size-4 shrink-0" />
                    {/if}
                  </div>
                {/each}
              </div>
            </div>
          </Popover.Content>
        </Popover.Root>
        <Button class="shrink-0" onclick={applyLanguage} disabled={!selected || applying}>
          {applying ? $t("device.language.applying") : $t("device.language.apply")}
        </Button>
      </div>
    </div>
    {#if error}
      <p class="text-sm text-destructive" role="alert">{error}</p>
    {:else if status}
      <p class="text-sm text-muted-foreground" role="status" aria-live="polite">{status}</p>
    {/if}
  </Card.Content>
</Card.Root>
