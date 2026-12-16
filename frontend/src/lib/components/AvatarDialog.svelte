<script lang="ts">
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Spinner } from "$lib/components/ui/spinner/index.js";
  import { Camera, Trash2 } from "lucide-svelte";
  import { t } from "svelte-i18n";
  import UserAvatar from "$lib/components/UserAvatar.svelte";
  import { identityStore } from "$lib/stores/identity.svelte";

  let { open = $bindable(false) }: { open?: boolean } = $props();

  const PREVIEW_SIZE = 256;
  const MAX_INPUT_BYTES = 10 * 1024 * 1024;
  const ACCEPTED_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"] as const;

  let fileInput: HTMLInputElement | undefined = $state();
  let canvas: HTMLCanvasElement | undefined = $state();
  let source = $state<HTMLImageElement | null>(null);
  let sourceName = $state("");
  let zoom = $state(1);
  let offsetX = $state(0);
  let offsetY = $state(0);
  let dragging = $state(false);
  let saving = $state(false);
  let removing = $state(false);
  let error = $state("");
  let sourceObjectURL = "";
  let dragStart = { x: 0, y: 0, offsetX: 0, offsetY: 0 };

  const me = $derived(identityStore.me);
  const busy = $derived(saving || removing);
  const hasUploadedAvatar = $derived(!!me?.avatar_url?.startsWith("/avatars/"));

  function clearSource() {
    if (sourceObjectURL) {
      URL.revokeObjectURL(sourceObjectURL);
      sourceObjectURL = "";
    }
    source = null;
    sourceName = "";
    zoom = 1;
    offsetX = 0;
    offsetY = 0;
    dragging = false;
  }

  function clampOffsets() {
    const img = source;
    if (!img) return;
    const base = Math.max(PREVIEW_SIZE / img.naturalWidth, PREVIEW_SIZE / img.naturalHeight) * zoom;
    const maxX = Math.max(0, (img.naturalWidth * base - PREVIEW_SIZE) / 2);
    const maxY = Math.max(0, (img.naturalHeight * base - PREVIEW_SIZE) / 2);
    offsetX = Math.max(-maxX, Math.min(maxX, offsetX));
    offsetY = Math.max(-maxY, Math.min(maxY, offsetY));
  }

  function paint(ctx: CanvasRenderingContext2D, img: HTMLImageElement, z: number, ox: number, oy: number) {
    ctx.clearRect(0, 0, PREVIEW_SIZE, PREVIEW_SIZE);
    const base = Math.max(PREVIEW_SIZE / img.naturalWidth, PREVIEW_SIZE / img.naturalHeight) * z;
    const width = img.naturalWidth * base;
    const height = img.naturalHeight * base;
    const x = (PREVIEW_SIZE - width) / 2 + ox;
    const y = (PREVIEW_SIZE - height) / 2 + oy;
    ctx.imageSmoothingEnabled = true;
    ctx.imageSmoothingQuality = "high";
    ctx.drawImage(img, x, y, width, height);
  }

  $effect(() => {
    if (open) return;
    clearSource();
    error = "";
    saving = false;
    removing = false;
  });

  $effect(() => {
    const img = source;
    const z = zoom;
    const ox = offsetX;
    const oy = offsetY;
    const element = canvas;
    if (!element || !img) return;
    const ctx = element.getContext("2d");
    if (!ctx) return;
    paint(ctx, img, z, ox, oy);
  });

  async function handleFileChange(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    error = "";
    if (!(ACCEPTED_TYPES as readonly string[]).includes(file.type)) {
      error = $t("me.avatar.invalidType");
      return;
    }
    if (file.size > MAX_INPUT_BYTES) {
      error = $t("me.avatar.tooLarge");
      return;
    }
    const objectURL = URL.createObjectURL(file);
    try {
      const img = new Image();
      await new Promise<void>((resolve, reject) => {
        img.onload = () => resolve();
        img.onerror = () => reject(new Error("image load failed"));
        img.src = objectURL;
      });
      if (sourceObjectURL) URL.revokeObjectURL(sourceObjectURL);
      sourceObjectURL = objectURL;
      sourceName = file.name;
      zoom = 1;
      offsetX = 0;
      offsetY = 0;
      source = img;
    } catch {
      URL.revokeObjectURL(objectURL);
      error = $t("me.avatar.invalidImage");
    }
  }

  function handleZoomInput(event: Event) {
    zoom = Number((event.currentTarget as HTMLInputElement).value);
    clampOffsets();
  }

  function handlePointerDown(event: PointerEvent) {
    if (!source || busy) return;
    const element = event.currentTarget as HTMLCanvasElement;
    element.setPointerCapture(event.pointerId);
    dragging = true;
    dragStart = { x: event.clientX, y: event.clientY, offsetX, offsetY };
  }

  function handlePointerMove(event: PointerEvent) {
    if (!dragging || !source) return;
    const element = event.currentTarget as HTMLCanvasElement;
    const rect = element.getBoundingClientRect();
    const factor = rect.width ? PREVIEW_SIZE / rect.width : 1;
    offsetX = dragStart.offsetX + (event.clientX - dragStart.x) * factor;
    offsetY = dragStart.offsetY + (event.clientY - dragStart.y) * factor;
    clampOffsets();
  }

  function handlePointerUp(event: PointerEvent) {
    if (!dragging) return;
    dragging = false;
    const element = event.currentTarget as HTMLCanvasElement;
    if (element.hasPointerCapture(event.pointerId)) {
      element.releasePointerCapture(event.pointerId);
    }
  }

  function canvasToBlob(element: HTMLCanvasElement): Promise<Blob> {
    return new Promise((resolve, reject) => {
      element.toBlob((blob) => {
        if (blob) resolve(blob);
        else reject(new Error("empty canvas"));
      }, "image/png");
    });
  }

  async function save() {
    if (busy || !source) return;
    error = "";
    saving = true;
    try {
      const output = document.createElement("canvas");
      output.width = PREVIEW_SIZE;
      output.height = PREVIEW_SIZE;
      const ctx = output.getContext("2d");
      if (!ctx) throw new Error("canvas unavailable");
      paint(ctx, source, zoom, offsetX, offsetY);
      const blob = await canvasToBlob(output);
      const file = new File([blob], sourceName || "avatar.png", { type: "image/png" });
      await identityStore.uploadAvatar(file);
      open = false;
    } catch (e) {
      console.error("failed to save avatar", e);
      error = $t("me.avatar.saveFailed");
    } finally {
      saving = false;
    }
  }

  async function remove() {
    if (busy) return;
    error = "";
    removing = true;
    try {
      await identityStore.removeAvatar();
      open = false;
    } catch (e) {
      console.error("failed to remove avatar", e);
      error = $t("me.avatar.removeFailed");
    } finally {
      removing = false;
    }
  }
</script>

<Dialog.Root bind:open>
  <Dialog.Content class="sm:max-w-md">
    <Dialog.Header>
      <Dialog.Title>{$t("me.avatar.title")}</Dialog.Title>
      <Dialog.Description>{$t("me.avatar.description")}</Dialog.Description>
    </Dialog.Header>

    <div class="flex flex-col items-center gap-4">
      {#if source}
        <canvas
          bind:this={canvas}
          width={PREVIEW_SIZE}
          height={PREVIEW_SIZE}
          class="size-56 max-w-full touch-none cursor-grab rounded-full border border-border bg-muted active:cursor-grabbing"
          aria-label={$t("me.avatar.preview")}
          onpointerdown={handlePointerDown}
          onpointermove={handlePointerMove}
          onpointerup={handlePointerUp}
          onpointercancel={handlePointerUp}></canvas>
        <div class="flex w-full flex-col gap-2">
          <label class="flex items-center gap-3 text-xs text-muted-foreground">
            <span class="shrink-0">{$t("me.avatar.zoom")}</span>
            <input
              type="range"
              min="1"
              max="3"
              step="0.01"
              value={zoom}
              aria-label={$t("me.avatar.zoom")}
              class="w-full accent-primary"
              oninput={handleZoomInput} />
          </label>
          <p class="text-center text-xs text-muted-foreground">{$t("me.avatar.cropHint")}</p>
        </div>
      {:else if me}
        <div class="flex size-56 items-center justify-center rounded-full border border-border bg-muted">
          <UserAvatar id={me.id} name={me.name} avatarUrl={me.avatar_url} size={192} />
        </div>
      {/if}

      <input
        bind:this={fileInput}
        type="file"
        accept="image/png,image/jpeg,image/gif,image/webp"
        class="sr-only"
        aria-label={$t("me.avatar.choose")}
        onchange={handleFileChange} />

      <div class="flex flex-wrap items-center justify-center gap-2">
        <Button variant="outline" onclick={() => fileInput?.click()} disabled={busy}>
          <Camera class="mr-1 size-4" />
          {source ? $t("me.avatar.chooseAnother") : $t("me.avatar.choose")}
        </Button>
        {#if hasUploadedAvatar && !source}
          <Button variant="ghost" onclick={remove} disabled={busy}>
            {#if removing}
              <Spinner />
            {:else}
              <Trash2 class="mr-1 size-4" />
            {/if}
            {$t("me.avatar.remove")}
          </Button>
        {/if}
      </div>
      {#if error}
        <p class="text-sm text-destructive" role="alert">{error}</p>
      {/if}
    </div>

    <Dialog.Footer>
      <Button variant="outline" onclick={() => (open = false)} disabled={busy}>
        {$t("common.cancel")}
      </Button>
      <Button onclick={save} disabled={busy || !source}>
        {#if saving}
          <Spinner />
        {/if}
        {$t("common.save")}
      </Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
