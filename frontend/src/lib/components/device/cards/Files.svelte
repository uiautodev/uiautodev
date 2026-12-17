<script lang="ts">
  import { onDestroy, tick } from "svelte";
  import { t } from "svelte-i18n";
  import { Button } from "$lib/components/ui/button/index.js";
  import Input from "$lib/components/ui/input/input.svelte";
  import { Spinner } from "$lib/components/ui/spinner";
  import { ArrowUp, Download, File as FileIcon, Folder, FolderPlus, RefreshCw, Trash2, Upload } from "lucide-svelte";
  import {
    createDeviceDirectory,
    deleteDeviceFile,
    downloadDeviceFile,
    listDeviceFiles,
    uploadDeviceFile,
  } from "$lib/api/api";
  import type { DeviceFile } from "$lib/api/schemas";
  import { cn } from "$lib/utils.js";

  let { deviceId, active = true, class: className = "", ...restProps } = $props();

  let remotePath = $state("/sdcard");
  let files = $state<DeviceFile[]>([]);
  let loading = $state(false);
  let loaded = $state(false);
  let error = $state("");
  let status = $state("");
  let busy = $state(false);
  let uploadPercent = $state(0);
  let uploading = $state(false);
  let newDirName = $state("");
  let fileInput: HTMLInputElement | undefined = $state();
  let lastDeviceId = "";

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } }; message?: string })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  function joinPath(base: string, name: string): string {
    const clean = base.endsWith("/") ? base.slice(0, -1) : base;
    return `${clean}/${name}`;
  }

  function parentPath(value: string): string {
    if (!value || value === "/") return "/";
    const clean = value.endsWith("/") ? value.slice(0, -1) : value;
    const index = clean.lastIndexOf("/");
    return index <= 0 ? "/" : clean.slice(0, index);
  }

  function fileName(value: string): string {
    const parts = value.split("/").filter(Boolean);
    return parts[parts.length - 1] ?? value;
  }

  function formatSize(bytes: number): string {
    if (!Number.isFinite(bytes) || bytes <= 0) return "";
    const units = ["B", "KB", "MB", "GB"];
    let value = bytes;
    let unit = 0;
    while (value >= 1024 && unit < units.length - 1) {
      value /= 1024;
      unit++;
    }
    return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`;
  }

  async function load(path = remotePath) {
    if (!deviceId) return;
    loading = true;
    error = "";
    try {
      const result = await listDeviceFiles(deviceId, path);
      remotePath = result.path || path;
      files = result.files ?? [];
      loaded = true;
    } catch (err) {
      error = errorMessage(err);
    } finally {
      loading = false;
    }
  }

  function openDirectory(entry: DeviceFile) {
    status = "";
    void load(entry.path);
  }

  function goUp() {
    if (remotePath === "/") return;
    status = "";
    void load(parentPath(remotePath));
  }

  function pickFile() {
    error = "";
    status = "";
    fileInput?.click();
  }

  async function onFileSelected(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    uploading = true;
    uploadPercent = 0;
    error = "";
    status = "";
    try {
      await uploadDeviceFile(deviceId, joinPath(remotePath, file.name), file, (percent) => {
        uploadPercent = percent;
      });
      status = $t("device.files.uploadSuccess", { values: { name: file.name } });
      await load();
    } catch (err) {
      error = $t("device.files.uploadFailed", { values: { error: errorMessage(err) } });
    } finally {
      uploading = false;
    }
  }

  async function createFolder() {
    const name = newDirName.trim();
    if (!name) return;
    busy = true;
    error = "";
    status = "";
    try {
      await createDeviceDirectory(deviceId, joinPath(remotePath, name));
      newDirName = "";
      status = $t("device.files.mkdirSuccess", { values: { name } });
      await load();
    } catch (err) {
      error = $t("device.files.mkdirFailed", { values: { error: errorMessage(err) } });
    } finally {
      busy = false;
    }
  }

  async function download(entry: DeviceFile) {
    busy = true;
    error = "";
    status = "";
    try {
      const blob = await downloadDeviceFile(deviceId, entry.path);
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = entry.name;
      document.body.appendChild(link);
      link.click();
      link.remove();
      URL.revokeObjectURL(url);
      status = $t("device.files.downloadStarted", { values: { name: entry.name } });
    } catch (err) {
      error = $t("device.files.downloadFailed", { values: { error: errorMessage(err) } });
    } finally {
      busy = false;
    }
  }

  async function remove(entry: DeviceFile) {
    if (
      typeof window !== "undefined" &&
      !window.confirm($t("device.files.deleteConfirm", { values: { name: entry.name } }))
    ) {
      return;
    }
    busy = true;
    error = "";
    status = "";
    try {
      await deleteDeviceFile(deviceId, entry.path);
      status = $t("device.files.deleteSuccess", { values: { name: entry.name } });
      await load();
    } catch (err) {
      error = $t("device.files.deleteFailed", { values: { error: errorMessage(err) } });
    } finally {
      busy = false;
    }
  }

  $effect(() => {
    if (!active) return;
    if (lastDeviceId !== deviceId) {
      lastDeviceId = deviceId;
      remotePath = "/sdcard";
      files = [];
      loaded = false;
      error = "";
      status = "";
    }
    if (!loaded) {
      void tick().then(() => load());
    }
  });

  onDestroy(() => {
    loaded = false;
  });
</script>

<div
  class={cn(
    "flex h-full min-h-0 flex-col gap-2 overflow-hidden rounded-md border border-border bg-background p-2",
    className,
  )}
  {...restProps}>
  <div class="flex flex-wrap items-center gap-1.5">
    <Button variant="outline" size="sm" onclick={goUp} disabled={loading || remotePath === "/"}>
      <ArrowUp />
      {$t("device.files.up")}
    </Button>
    <code class="min-w-0 flex-1 truncate rounded bg-muted px-2 py-1 text-xs text-foreground" title={remotePath}>
      {remotePath}
    </code>
    <Button variant="outline" size="icon" onclick={() => load()} disabled={loading} aria-label={$t("common.refresh")}>
      {#if loading}
        <Spinner class="size-4" />
      {:else}
        <RefreshCw />
      {/if}
    </Button>
    <input
      bind:this={fileInput}
      type="file"
      class="hidden"
      aria-label={$t("device.files.upload")}
      onchange={onFileSelected} />
    <Button size="sm" onclick={pickFile} disabled={loading || uploading}>
      <Upload />
      {$t("device.files.upload")}
    </Button>
  </div>

  <div class="flex flex-wrap items-center gap-1.5">
    <Input
      bind:value={newDirName}
      placeholder={$t("device.files.folderNamePlaceholder")}
      class="h-8 min-w-40 flex-1"
      disabled={busy}
      onkeydown={(event) => event.key === "Enter" && createFolder()} />
    <Button variant="outline" size="sm" onclick={createFolder} disabled={busy || !newDirName.trim()}>
      <FolderPlus />
      {$t("device.files.newFolder")}
    </Button>
  </div>

  {#if uploading}
    <div class="flex items-center gap-1.5 text-xs text-muted-foreground">
      <Spinner class="size-3" />
      <span>{$t("device.files.uploading", { values: { percent: uploadPercent } })}</span>
    </div>
  {/if}
  {#if error}
    <p class="text-xs text-destructive" role="alert">{error}</p>
  {/if}
  {#if status}
    <p class="text-xs text-muted-foreground">{status}</p>
  {/if}

  <div class="min-h-0 flex-1 overflow-auto rounded-md border border-border">
    {#if loading && files.length === 0}
      <div class="flex h-full items-center justify-center p-4 text-muted-foreground">
        <Spinner class="size-5" />
      </div>
    {:else if files.length === 0}
      <div class="flex h-full items-center justify-center p-4 text-sm text-muted-foreground">
        {$t("device.files.empty")}
      </div>
    {:else}
      <div class="divide-y divide-border">
        {#each files as entry (entry.path)}
          <div class="flex items-center gap-2 px-2 py-1.5 text-sm hover:bg-muted/50">
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-2 text-left"
              onclick={() => entry.type === "directory" && openDirectory(entry)}
              disabled={entry.type !== "directory"}>
              {#if entry.type === "directory"}
                <Folder class="size-4 shrink-0 text-amber-500" />
              {:else}
                <FileIcon class="size-4 shrink-0 text-muted-foreground" />
              {/if}
              <span class="truncate text-foreground">{entry.name}</span>
            </button>
            <span class="w-20 shrink-0 text-right text-xs text-muted-foreground">
              {entry.type === "file" ? formatSize(entry.size) : ""}
            </span>
            {#if entry.type === "file"}
              <Button
                variant="ghost"
                size="icon"
                class="size-7 shrink-0"
                onclick={() => download(entry)}
                disabled={busy}
                aria-label={$t("device.files.download")}
                title={$t("device.files.download")}>
                <Download />
              </Button>
            {/if}
            <Button
              variant="ghost"
              size="icon"
              class="size-7 shrink-0 text-destructive hover:text-destructive"
              onclick={() => remove(entry)}
              disabled={busy}
              aria-label={$t("device.files.delete")}
              title={$t("device.files.delete")}>
              <Trash2 />
            </Button>
          </div>
        {/each}
      </div>
    {/if}
  </div>
</div>
