<script lang="ts">
  let { size = 24, ...restProps } = $props();
</script>

<svg
  xmlns="http://www.w3.org/2000/svg"
  viewBox="0 0 24 24"
  width={size}
  height={size}
  fill="none"
  aria-hidden="true"
  {...restProps}>
  <!-- Hand-drawn ensō: an open brush circle with a small gap on the left. -->
  <path
    d="M4.2 9.46A8.2 8.2 0 1 1 4.2 14.54"
    stroke="currentColor"
    stroke-width="2.8"
    stroke-linecap="round" />
</svg>
