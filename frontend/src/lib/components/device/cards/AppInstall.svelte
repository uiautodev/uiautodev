<script lang="ts">
  import { onDestroy } from "svelte";
  import { getTask, installDeviceApp } from "$lib/api/api";
  import { appPackageExtension, type Task } from "$lib/api/schemas";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Progress } from "$lib/components/ui/progress/index.js";
  import { Spinner } from "$lib/components/ui/spinner/index.js";
  import { t } from "svelte-i18n";

  const { deviceId, platform = "", deviceType = "", ...restProps } = $props();

  const extension = $derived(appPackageExtension(platform));
  const accept = $derived(extension || undefined);

  type InstallPhase = "idle" | "uploading" | "queued" | "installing" | "finalizing";

  let fileInput = $state<HTMLInputElement>();
  let selected = $state<File | null>(null);
  let phase = $state<InstallPhase>("idle");
  let percent = $state(0);
  let error = $state("");
  let status = $state("");

  const installing = $derived(phase !== "idle");
  // An install is bounded by the backend, but a lost task must not poll
  // forever. This also covers a server restart that dropped the in-memory task.
  const pollTimeoutMs = 15 * 60 * 1000;
  let followGeneration = 0;

  onDestroy(() => {
    followGeneration++;
  });

  function applyTask(task: Task) {
    if (task.status === "queued") {
      phase = "queued";
      percent = 0;
    } else if (task.status === "running") {
      percent = task.progress.percent ?? 0;
      phase = task.progress.stage === "finalizing" ? "finalizing" : "installing";
    }
  }

  function taskGone(err: unknown): boolean {
    return (err as { response?: { status?: number } })?.response?.status === 404;
  }

  // The install request returns as soon as the package is uploaded; the device
  // keeps installing in a task, so follow it until it reaches a terminal state.
  // A 404 means the server no longer tracks it (retention or a restart); that
  // is not an install failure, so stop polling without blaming the device.
  async function followTask(id: string): Promise<Task | null> {
    const generation = ++followGeneration;
    const deadline = Date.now() + pollTimeoutMs;
    while (generation === followGeneration && Date.now() <= deadline) {
      let task: Task;
      try {
        task = await getTask(id);
      } catch (err) {
        if (taskGone(err)) return null;
        throw err;
      }
      if (generation !== followGeneration) return null;
      applyTask(task);
      if (task.status === "succeeded" || task.status === "failed") return task;
      await new Promise((resolve) => setTimeout(resolve, 300));
    }
    return null;
  }

  function progressText(): string {
    switch (phase) {
      case "uploading":
        return $t("device.appInstall.uploading", { values: { percent } });
      case "queued":
        return $t("device.appInstall.queued");
      case "installing":
        return $t(percent > 0 ? "device.appInstall.pushingProgress" : "device.appInstall.installingProgress", {
          values: { percent },
        });
      case "finalizing":
        return $t("device.appInstall.finalizing");
      default:
        return "";
    }
  }

  function errorMessage(err: unknown): string {
    const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message;
    if (message) return message;
    return err instanceof Error ? err.message : String(err);
  }

  function resetSelection() {
    selected = null;
    if (fileInput) fileInput.value = "";
  }

  function chooseFile() {
    error = "";
    status = "";
    fileInput?.click();
  }

  function onFileChange(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    error = "";
    status = "";
    if (!file) {
      selected = null;
      return;
    }
    if (!file.name.toLowerCase().endsWith(extension)) {
      resetSelection();
      error = $t("device.appInstall.invalidFile", { values: { ext: extension } });
      return;
    }
    selected = file;
  }

  async function install() {
    if (!deviceId || !selected || installing) return;
    const name = selected.name;
    const file = selected;
    phase = "uploading";
    percent = 0;
    error = "";
    status = "";
    try {
      const task = await installDeviceApp(deviceId, file, (uploaded) => {
        if (phase === "uploading") percent = uploaded;
      });
      applyTask(task);
      const final = await followTask(task.id);
      if (!final) {
        status = $t("device.appInstall.untracked");
        resetSelection();
        return;
      }
      if (final.status === "failed") {
        error = $t("device.appInstall.failed", { values: { error: final.error || "" } });
      } else {
        status = $t("device.appInstall.success", { values: { name } });
        resetSelection();
      }
    } catch (err) {
      error = $t("device.appInstall.failed", { values: { error: errorMessage(err) } });
    } finally {
      phase = "idle";
    }
  }
</script>

<Card.Root {...restProps}>
  <Card.Header>
    <Card.Title>{$t("device.appInstall.title")}</Card.Title>
    <Card.Description>
      {$t("device.appInstall.description", { values: { ext: extension } })}
    </Card.Description>
  </Card.Header>
  <Card.Content class="flex flex-col gap-2">
    <input
      bind:this={fileInput}
      type="file"
      {accept}
      class="hidden"
      aria-label={$t("device.appInstall.chooseFile")}
      onchange={onFileChange} />
    <div class="flex flex-wrap items-center gap-2">
      <Button onclick={chooseFile} disabled={installing} variant="outline">
        {$t("device.appInstall.chooseFile")}
      </Button>
      <Button onclick={install} disabled={!selected || installing}>
        {installing ? $t("device.appInstall.installing") : $t("device.appInstall.install")}
      </Button>
    </div>
    {#if phase === "uploading" || phase === "installing"}
      <Progress value={percent} />
      <p class="text-sm text-muted-foreground">{progressText()}</p>
    {:else if phase === "queued" || phase === "finalizing"}
      <div class="flex items-center gap-2 text-sm text-muted-foreground">
        <Spinner />
        <span>{progressText()}</span>
      </div>
    {/if}
    {#if selected}
      <p class="truncate text-sm text-muted-foreground">{selected.name}</p>
    {/if}
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if status}
      <p class="text-sm text-muted-foreground">{status}</p>
    {/if}
  </Card.Content>
</Card.Root>
