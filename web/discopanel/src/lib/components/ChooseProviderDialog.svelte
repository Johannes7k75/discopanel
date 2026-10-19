<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import {
		Dialog,
		DialogContent,
		DialogDescription,
		DialogFooter,
		DialogHeader,
		DialogTitle
	} from '$lib/components/ui/dialog';
	import { Loader2, HelpCircle, X, Search } from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import {
		ModSource,
		type Mod,
		type Server
	} from '$lib/proto/discopanel/v1/storage_pb';
	import { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';

	interface Props {
		open: boolean;
		server: Server;
		// Mods that need a provider picked. Each will be processed individually
		// against the chosen indexer.
		mods: Mod[];
		// Called when the user finishes (or cancels). After the run the caller
		// should reload the mod list to see adopted sources.
		onClose: () => void;
		onAdopted?: () => void;
	}

	let { open, server, mods, onClose, onAdopted }: Props = $props();

	let indexer = $state<ModIndexer>(ModIndexer.MODRINTH);
	let skipAll = $state(false);
	let running = $state(false);
	let done = $state(0);
	let total = $state(0);
	let completed = $state(false);
	let runMods = $state<Mod[]>([]);
	let adoptions = $state<Array<{ fileName: string; ok: boolean; message: string }>>(
		[]
	);

	$effect(() => {
		if (!open) {
			adoptions = [];
			done = 0;
			total = 0;
			running = false;
			skipAll = false;
			completed = false;
			runMods = [];
		}
	});

	async function run() {
		if (running || completed || skipAll || mods.length === 0) return;
		runMods = [...mods];
		const runIndexer = indexer;
		running = true;
		total = runMods.length;
		for (const m of runMods) {
			try {
				const resp = await rpcClient.mod.ensureModMetadata({
					serverId: server.id,
					fileName: m.fileName,
					indexer: runIndexer
				});
				adoptions = [
					...adoptions,
					{
						fileName: m.fileName,
						ok: resp.adopted,
						message: resp.message || (resp.adopted ? 'identified' : 'no match')
					}
				];
			} catch (err) {
				adoptions = [
					...adoptions,
					{ fileName: m.fileName, ok: false, message: 'error' }
				];
				console.error(err);
			}
			done = done + 1;
		}
		running = false;
		completed = true;
		const adopted = adoptions.filter((a) => a.ok).length;
		if (adopted > 0) {
			notify.success(`Identified ${adopted} of ${runMods.length} mods`);
		} else {
			notify.warning('No matches found on the chosen platform');
		}
		onAdopted?.();
	}

	function handlePrimaryAction() {
		if (skipAll || completed) {
			onClose();
			return;
		}
		void run();
	}

	let canRun = $derived(mods.length > 0 && !running && !completed);
	let displayMods = $derived(runMods.length > 0 ? runMods : mods);
</script>

<Dialog
	{open}
	onOpenChange={(o) => {
		if (!o) onClose();
	}}
>
	<DialogContent class="max-w-lg">
		<DialogHeader>
			<DialogTitle class="flex items-center gap-2">
				<HelpCircle class="size-4 text-status-busy" />
				Identify mod sources
			</DialogTitle>
			<DialogDescription>
				{displayMods.length} {displayMods.length === 1 ? 'mod needs' : 'mods need'} a platform before
				DiscoPanel can check for updates. Pick the store the jar came from, or skip
				to leave it as a manual upload.
			</DialogDescription>
		</DialogHeader>

		<div class="space-y-3">
			<div class="grid grid-cols-2 gap-1.5">
				<button
					type="button"
					class="rounded-md border px-3 py-2 text-sm transition-colors {indexer ===
					ModIndexer.MODRINTH
						? 'border-primary bg-primary/5'
						: 'hover:bg-accent/40'}"
					disabled={running || completed}
					aria-pressed={indexer === ModIndexer.MODRINTH}
					onclick={() => (indexer = ModIndexer.MODRINTH)}
				>
					Modrinth
				</button>
				<button
					type="button"
					class="rounded-md border px-3 py-2 text-sm transition-colors {indexer ===
					ModIndexer.CURSEFORGE
						? 'border-primary bg-primary/5'
						: 'hover:bg-accent/40'}"
					disabled={running || completed}
					aria-pressed={indexer === ModIndexer.CURSEFORGE}
					onclick={() => (indexer = ModIndexer.CURSEFORGE)}
				>
					CurseForge
				</button>
			</div>

			<label class="flex cursor-pointer items-center gap-2 text-sm">
				<input type="checkbox" bind:checked={skipAll} class="size-4" disabled={running || completed} />
				<span>Skip all (leave as manual upload)</span>
			</label>

			{#if displayMods.length > 0 && !completed}
				<div class="rounded-md border bg-muted/20 p-2">
					<p class="mb-1 text-[11px] text-muted-foreground uppercase tracking-wider">
						Mods to identify
					</p>
					<ul class="space-y-0.5 text-sm">
						{#each displayMods as m (m.fileName)}
							<li class="flex items-center justify-between gap-2">
								<span class="truncate">{m.fileName}</span>
								<Badge variant="secondary" class="text-[10px]">manual</Badge>
							</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if adoptions.length > 0 && !skipAll}
				<div class="rounded-md border bg-muted/20 p-2">
					<p class="mb-1 text-[11px] text-muted-foreground uppercase tracking-wider">
						Result
					</p>
					<ul class="space-y-0.5 text-sm">
						{#each adoptions as a (a.fileName)}
							<li class="flex items-center justify-between gap-2">
								<span class="truncate text-xs">{a.fileName}</span>
								{#if a.ok}
									<Badge variant="default" class="text-[10px]">identified</Badge>
								{:else}
									<Badge variant="outline" class="text-[10px]">{a.message}</Badge>
								{/if}
							</li>
						{/each}
					</ul>
				</div>
			{/if}
		</div>

		<DialogFooter>
			<Button variant="outline" onclick={onClose} disabled={running}>Close</Button>
			<Button onclick={handlePrimaryAction} disabled={running || (!skipAll && !completed && !canRun)}>
				{#if running}
					<Loader2 class="size-4 animate-spin" />
					Identifying {done}/{total}...
				{:else if completed}
					Done
				{:else if skipAll}
					Skip
				{:else}
					<Search class="size-4" />
					Identify
				{/if}
			</Button>
		</DialogFooter>
	</DialogContent>
</Dialog>
