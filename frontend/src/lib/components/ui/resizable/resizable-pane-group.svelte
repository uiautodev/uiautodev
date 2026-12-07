<script lang="ts">
	import * as ResizablePrimitive from "paneforge";
	import { cn } from "$lib/utils.js";

	let {
		ref = $bindable(null),
		this: paneGroup = $bindable(),
		class: className,
		...restProps
	}: ResizablePrimitive.PaneGroupProps & {
		this?: ResizablePrimitive.PaneGroup;
	} = $props();

	// Re-exported so consumers that bind this wrapper can still inspect and
	// reset the split after a direction change without remounting the panes.
	export function getLayout() {
		return paneGroup?.getLayout() ?? [];
	}

	export function setLayout(layout: number[]) {
		paneGroup?.setLayout(layout);
	}
</script>

<ResizablePrimitive.PaneGroup
	bind:this={paneGroup}
	data-slot="resizable-pane-group"
	class={cn("flex h-full w-full data-[direction=vertical]:flex-col", className)}
	{...restProps}
/>
