<script lang="ts">
  import AppHeader from "$lib/components/AppHeader.svelte";
  import EmulatorManager from "$lib/components/emulators/EmulatorManager.svelte";
  import ManagementAuthGate from "$lib/components/emulators/ManagementAuthGate.svelte";
</script>

<div class="flex h-full flex-col bg-background">
  <AppHeader active="emulators" />

  <main class="flex-1 overflow-y-auto p-4">
    <div class="mx-auto w-full max-w-3xl">
      <ManagementAuthGate>
        {#snippet children(token, onAuthExpired)}
          <EmulatorManager {token} onAuthExpired={onAuthExpired} />
        {/snippet}
      </ManagementAuthGate>
    </div>
  </main>
</div>
