<script lang="ts">
  import { t } from "svelte-i18n";
  import { Eye, Users } from "lucide-svelte";
  import AvatarStack from "$lib/components/AvatarStack.svelte";
  import type { Occupancy } from "$lib/api/schemas";
  import { presenceLabelKey } from "./presence-label";

  let {
    occupancy,
    mineId = "",
    showAvatars = true,
  }: {
    occupancy?: Occupancy;
    mineId?: string;
    showAvatars?: boolean;
  } = $props();

  const state = $derived(occupancy?.state ?? "free");
  // null for own/free devices: the label is only a hint about states the user
  // cannot control or that need attention.
  const labelKey = $derived(presenceLabelKey(occupancy?.state));

  const tone = $derived.by(() => {
    switch (state) {
      case "readonly":
        return "text-sky-600 dark:text-sky-400";
      case "busy":
        return "text-amber-600 dark:text-amber-400";
      case "preempted":
        return "text-destructive";
      default:
        return "text-muted-foreground";
    }
  });

  const dotClass = $derived.by(() => {
    switch (state) {
      case "readonly":
        return "bg-sky-500";
      case "busy":
        return "bg-amber-500";
      case "preempted":
        return "bg-destructive";
      default:
        return "bg-muted-foreground/40";
    }
  });

  const observers = $derived(occupancy?.observers ?? []);
  const otherOccupants = $derived((occupancy?.occupants ?? []).filter((occupant) => occupant.id !== mineId));
  const showStack = $derived(showAvatars && otherOccupants.length > 0);
  // Shared-link viewers are not device sessions, so they are reported
  // separately. A viewer's own view marks the occupancy as shared and hides
  // the list: the applicant is the one who watches the viewers.
  const sharedViewers = $derived(occupancy?.shared === true ? [] : (occupancy?.shared_viewers ?? []));
  const sharedViewerNames = $derived(
    sharedViewers
      .map((viewer) => viewer.nickname || viewer.name)
      .filter(Boolean)
      .join("、"),
  );
  const sharedViewersTitle = $derived(
    sharedViewerNames ? `${$t("presence.sharedViewers")}: ${sharedViewerNames}` : $t("presence.sharedViewers"),
  );
</script>

<!-- isolate keeps the avatars' z-10 badge below the sticky actions column. -->
<div class="flex shrink-0 items-center gap-2 min-w-0 isolate">
  {#if occupancy}
    {#if labelKey}
      <span class="inline-flex items-center gap-1.5 whitespace-nowrap text-sm {tone}">
        <span class="size-2 rounded-full {dotClass}"></span>
        {$t(labelKey)}
      </span>
    {/if}
    {#if showStack}
      <AvatarStack occupants={otherOccupants} {mineId} size={20} max={3} />
    {/if}
    {#if observers.length > 0}
      <span class="inline-flex items-center gap-0.5 text-xs text-muted-foreground" title={$t("presence.observers")}>
        <Eye class="size-3.5" />
        {observers.length}
      </span>
    {/if}
    {#if sharedViewers.length > 0}
      <span class="inline-flex items-center gap-0.5 whitespace-nowrap text-xs text-muted-foreground" title={sharedViewersTitle}>
        <Users class="size-3.5" />
        {sharedViewers.length}
      </span>
      {#if showAvatars}
        <AvatarStack occupants={sharedViewers} size={20} max={3} />
      {/if}
    {/if}
  {/if}
</div>
