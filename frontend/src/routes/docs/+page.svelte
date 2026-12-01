<script lang="ts">
  import AppHeader from "$lib/components/AppHeader.svelte";
  import DocsBrowser from "$lib/components/docs/DocsBrowser.svelte";
</script>

<div class="flex h-full flex-col bg-background">
  <AppHeader active="docs" />

  <main class="flex-1 overflow-y-auto">
    <DocsBrowser />
  </main>
</div>
