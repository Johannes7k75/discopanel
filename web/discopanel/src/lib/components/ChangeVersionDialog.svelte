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
	import {
		Loader2,
		Download
	} from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import {
		ReleaseType,
		type Mod,
		type Server
	} from '$lib/proto/discopanel/v1/storage_pb';
	import { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';
	import { formatDate } from '$lib/utils/time';
	import type { Timestamp } from '@bufbuild/protobuf/wkt';
	import { untrack } from 'svelte';

	interface Props {
		open: boolean;
		server: Server;
		mod: Mod | null;
		onClose: () => void;
		onChanged?: () => void;
	}

	let { open, server, mod, onClose, onChanged }: Props = $props();

	type VersionRow = {
		versionId: string;
		versionNumber: string;
		releaseType: ReleaseType;
		fileDate?: Timestamp;
		downloads: number;
		fileName: string;
		hash: string;
		hashAlgo: string;
		gameVersions: string[];
		loaders: string[];
		downloadUrl: string;
	};

	let versions = $state<VersionRow[]>([]);
	let loading = $state(false);
	let switchingTo = $state<string>('');
	let indexer = $state<ModIndexer>(ModIndexer.MODRINTH);

	$effect(() => {
		if (open && mod) {
			untrack(() => loadVersions());
		} else {
			versions = [];
			switchingTo = '';
		}
	});

	function platformName(idx: ModIndexer): string {
		return idx === ModIndexer.MODRINTH ? 'Modrinth' : 'CurseForge';
	}

	function modSourceToIndexer(source: number): ModIndexer {
		if (source === 2) return ModIndexer.CURSEFORGE;
		if (source === 3) return ModIndexer.MODRINTH;
		return ModIndexer.UNSPECIFIED;
	}

	function isCompatible(v: VersionRow): boolean {
		const mc = server.mcVersion || '';
		const loader = modLoaderName(server.modLoader);
		if (mc && v.gameVersions.length > 0 && !v.gameVersions.includes(mc)) return false;
		if (loader && v.loaders.length > 0 && !v.loaders.includes(loader)) return false;
		return true;
	}

	function modLoaderName(loader: number): string {
		switch (loader) {
			case 2:
				return 'forge';
			case 3:
				return 'fabric';
			case 4:
				return 'quilt';
			case 16:
				return 'neoforge';
			default:
				return '';
		}
	}

	async function loadVersions() {
		if (!mod) return;
		loading = true;
		indexer = modSourceToIndexer(mod.modSource);
		if (indexer === ModIndexer.UNSPECIFIED || !mod.sourceProjectId) {
			loading = false;
			return;
		}
		try {
			const resp = await rpcClient.mod.getModVersions({
				serverId: server.id,
				indexer,
				projectId: mod.sourceProjectId,
				gameVersion: server.mcVersion || '',
				loader: modLoaderName(server.modLoader)
			});
			versions = (resp.versions || []).map((v) => ({
				versionId: v.versionId,
				versionNumber: v.versionNumber,
				releaseType: v.releaseType,
				fileDate: v.fileDate as Timestamp | undefined,
				downloads: v.downloads,
				fileName: v.fileName,
				hash: v.hash,
				hashAlgo: v.hashAlgo,
				gameVersions: v.gameVersions || [],
				loaders: v.loaders || [],
				downloadUrl: v.downloadUrl
			}));
		} catch (err) {
			notify.error('Could not load versions');
			console.error(err);
		} finally {
			loading = false;
		}
	}

	async function pickVersion(v: VersionRow) {
		if (!mod) return;
		if (v.versionId === mod.sourceVersionId) return;
		switchingTo = v.versionId;
		try {
			const resp = await rpcClient.mod.changeModVersion({
				serverId: server.id,
				fileName: mod.fileName,
				indexer,
				projectId: mod.sourceProjectId,
				versionId: v.versionId
			});
			notify.success(`Switched to ${v.versionNumber}`);
			onChanged?.();
			onClose();
		} catch (err) {
			notify.error('Could not change version');
			console.error(err);
		} finally {
			switchingTo = '';
		}
	}

	let currentVersionId = $derived(mod?.sourceVersionId || '');
</script>

<Dialog
	{open}
	onOpenChange={(o) => {
		if (!o) onClose();
	}}
>
	<DialogContent class="max-w-lg max-h-[80vh] overflow-hidden">
		<DialogHeader>
			<DialogTitle>
				Change version{mod ? `: ${mod.displayName}` : ''}
			</DialogTitle>
			<DialogDescription>
				{#if mod}
					Pick a version from {platformName(indexer)}. The jar on disk gets replaced
					in place; the file name stays the same.
				{/if}
			</DialogDescription>
		</DialogHeader>

		<div class="min-h-0 flex-1 overflow-y-auto pr-1">
			{#if loading}
				<div
					class="flex items-center justify-center gap-2 py-8 text-sm text-muted-foreground"
				>
					<Loader2 class="size-4 animate-spin" />Loading versions...
				</div>
			{:else if versions.length === 0}
				<div
					class="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground"
				>
					{mod?.modSource === 0 || mod?.modSource === 1
						? 'Mod source is unknown. Identify the mod first, then come back.'
						: 'No versions available for this mod.'}
				</div>
			{:else}
				<ul class="space-y-1">
					{#each versions as v (v.versionId)}
						{@const isCurrent = v.versionId === currentVersionId}
						{@const switching = switchingTo === v.versionId}
						{@const incompatible = !isCompatible(v)}
						<li>
							<button
								type="button"
								disabled={switching || isCurrent}
								onclick={() => pickVersion(v)}
								class="flex w-full items-center gap-3 rounded-md border p-2 text-left transition-colors hover:bg-accent/40 disabled:opacity-60 {isCurrent
									? 'border-primary/40 bg-primary/5'
									: ''} {incompatible ? 'opacity-60' : ''}"
							>
								<div class="min-w-0 flex-1">
									<div class="flex flex-wrap items-center gap-2">
										<span class="truncate text-sm font-medium">
											{v.versionNumber}
										</span>
										{#if v.releaseType === ReleaseType.BETA}
											<Badge variant="outline" class="text-[10px]">beta</Badge>
										{:else if v.releaseType === ReleaseType.ALPHA}
											<Badge variant="outline" class="text-[10px]">alpha</Badge>
										{/if}
										{#if isCurrent}
											<Badge variant="default" class="text-[10px]">installed</Badge>
										{/if}
										{#if incompatible}
											<Badge variant="outline" class="text-[10px]">incompatible</Badge>
										{/if}
									</div>
									<p class="mt-0.5 text-[11px] text-muted-foreground">
										{v.downloads.toLocaleString()} downloads
										{#if v.fileDate}
											· {formatDate(v.fileDate)}
										{/if}
									</p>
								</div>
								{#if switching}
									<Loader2 class="size-4 shrink-0 animate-spin" />
								{:else if !isCurrent}
									<Download
										class="size-4 shrink-0 text-muted-foreground"
									/>
								{/if}
							</button>
						</li>
					{/each}
				</ul>
			{/if}
		</div>

		<DialogFooter>
			<Button variant="outline" onclick={onClose} disabled={!!switchingTo}>
				Cancel
			</Button>
		</DialogFooter>
	</DialogContent>
</Dialog>
