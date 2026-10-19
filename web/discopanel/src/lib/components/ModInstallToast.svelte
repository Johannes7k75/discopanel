<script lang="ts">
	import { Loader2, CheckCircle2, XCircle, X, ChevronUp, Maximize2 } from '@lucide/svelte';
	import { Button } from '$lib/components/ui/button';
	import { modInstall } from '$lib/stores/mod-install.svelte';

	interface Props {
		// Called when the user clicks the Expand button on the toast.
		// The parent typically uses this to re-open the AddModDialog
		// with the current install state still visible.
		onExpand?: () => void;
	}

	let { onExpand }: Props = $props();
	let expanded = $state(false);

	// Auto-dismiss the toast a few seconds after the last install settles.
	// Failed installs still auto-dismiss; the user can keep the toast
	// around by opening the dialog (which cancels the timer via the
	// $effect re-run when active flips back to true).
	const AUTO_DISMISS_MS = 5000;

	$effect(() => {
		if (modInstall.active) return;
		if (modInstall.total === 0) return;
		const timer = setTimeout(() => modInstall.reset(), AUTO_DISMISS_MS);
		return () => clearTimeout(timer);
	});

	function dismiss() {
		// The store keeps its items so the activity ledger / onInstalled
		// flow still runs; we just stop showing the toast.
		modInstall.reset();
	}
</script>

{#if modInstall.active || modInstall.total > 0}
	<div
		class="pointer-events-auto fixed right-4 bottom-[calc(1.75rem+env(safe-area-inset-bottom,0px)+1rem)] z-50 w-80 overflow-hidden rounded-lg border bg-card shadow-lg"
	>
		<div class="flex items-center gap-3 p-3">
			{#if modInstall.active}
				<Loader2 class="size-4 shrink-0 animate-spin text-status-busy" />
			{:else if modInstall.failed > 0}
				<XCircle class="size-4 shrink-0 text-status-danger" />
			{:else}
				<CheckCircle2 class="size-4 shrink-0 text-status-ok" />
			{/if}
			<div class="min-w-0 flex-1">
				<p class="truncate text-sm font-medium">
					{modInstall.active
						? `Installing ${modInstall.done}/${modInstall.total}`
						: modInstall.failed > 0
							? `Installed with ${modInstall.failed} failure${modInstall.failed === 1 ? '' : 's'}`
							: `Installed ${modInstall.total} mods`}
				</p>
				<div class="mt-1 h-1 w-full overflow-hidden rounded-full bg-muted">
					<div
						class="h-full transition-all {modInstall.failed > 0
							? 'bg-status-danger'
							: 'bg-status-busy'}"
						style="width: {modInstall.total > 0
							? (modInstall.done / modInstall.total) * 100
							: 0}%"
					></div>
				</div>
			</div>
			{#if onExpand && modInstall.total > 0}
				<Button
					size="icon"
					variant="ghost"
					class="size-6 shrink-0"
					title="Open the install dialog"
					onclick={onExpand}
				>
					<Maximize2 class="size-3.5" />
				</Button>
			{/if}
			<Button
				size="icon"
				variant="ghost"
				class="size-6 shrink-0"
				title={expanded ? 'Hide details' : 'Show details'}
				onclick={() => (expanded = !expanded)}
			>
				<ChevronUp class="size-3.5 transition-transform {expanded ? 'rotate-180' : ''}" />
			</Button>
			<Button
				size="icon"
				variant="ghost"
				class="size-6 shrink-0"
				title="Dismiss"
				onclick={dismiss}
			>
				<X class="size-3.5" />
			</Button>
		</div>
		{#if expanded}
			<div class="max-h-48 space-y-0.5 overflow-y-auto border-t p-2 text-xs">
				{#each modInstall.items as item (item.projectId)}
					<div class="flex items-center gap-2 px-1.5 py-0.5">
						{#if item.status === 'installing'}
							<Loader2 class="block size-3 shrink-0 animate-spin text-status-busy" />
						{:else if item.status === 'done'}
							<CheckCircle2 class="size-3 shrink-0 text-status-ok" />
						{:else if item.status === 'failed'}
							<XCircle class="size-3 shrink-0 text-status-danger" />
						{:else}
							<div class="size-2 shrink-0 rounded-full bg-muted-foreground/30"></div>
						{/if}
						<span
							class="truncate {item.status === 'failed' ? 'text-status-danger' : ''}"
						>
							{item.title}
						</span>
					</div>
				{/each}
			</div>
		{/if}
	</div>
{/if}
