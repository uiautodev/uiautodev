<script lang="ts">
  import { Cloud } from "lucide-svelte";

  let { size = 24, active = false, ...restProps } = $props();
</script>

<Cloud {size} color={active ? "#0ea5e9" : "currentColor"} {...restProps} />
