<script lang="ts">
  let { method, class: className = "" }: { method: string; class?: string } = $props();

  const styles: Record<string, string> = {
    GET: "bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300",
    POST: "bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300",
    PUT: "bg-sky-100 text-sky-700 dark:bg-sky-950 dark:text-sky-300",
    PATCH: "bg-violet-100 text-violet-700 dark:bg-violet-950 dark:text-violet-300",
    DELETE: "bg-rose-100 text-rose-700 dark:bg-rose-950 dark:text-rose-300",
    ANY: "bg-muted text-muted-foreground",
  };

  const upper = $derived(method.toUpperCase());
  const style = $derived(styles[upper] ?? styles.ANY);
</script>

<span
  class="inline-flex w-16 shrink-0 items-center justify-center rounded px-1.5 py-0.5 font-mono text-xs font-bold leading-5 {style} {className}">
  {upper}
</span>
