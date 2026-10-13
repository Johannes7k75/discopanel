<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import {
		Select,
		SelectContent,
		SelectItem,
		SelectTrigger
	} from '$lib/components/ui/select';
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
		Search,
		Package,
		Download,
		ExternalLink
	} from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import {
		ReleaseType,
		ReleaseTypeSchema,
		type Server
	} from '$lib/proto/discopanel/v1/storage_pb';
	import { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';
	import { enumLabel } from '$lib/proto-meta';
	import { formatDate } from '$lib/utils/time';

	type SearchHit = {
		projectId: string;
		slug: string;
		title: string;
		description: string;
		author: string;
		iconUrl: string;
		downloads: number;
		pageUrl: string;
	};
	type VersionHit = {
		versionId: string;
		displayName: string;
		versionNumber: string;
		releaseType: ReleaseType;
		fileDate?: import('@bufbuild/protobuf/wkt').Timestamp;
		downloads: number;
		fileName: string;
	};

	interface Props {
		open: boolean;
		server: Server;
		onClose: () => void;
		onInstalled?: () => void;
	}

	let { open, server, onClose, onInstalled }: Props = $props();

	let indexer = $state<ModIndexer>(ModIndexer.MODRINTH);
	let query = $state('');
	let gameVersion = $state('');
	let loader = $state('fabric');
	let page = $state(1);
	let loading = $state(false);
	let installing = $state(false);
	let results = $state<SearchHit[]>([]);
	let total = $state(0);
	let pickedProjectId = $state('');
	let pickedProjectTitle = $state('');
	let versions = $state<VersionHit[]>([]);
	let loadingVersions = $state(false);
	let pickedVersionId = $state('');
	let fileNameOverride = $state('');

	$effect(() => {
		if (!open) {
			results = [];
			versions = [];
			page = 1;
			query = '';
			pickedProjectId = '';
			pickedProjectTitle = '';
			pickedVersionId = '';
			fileNameOverride = '';
		} else {
			const loaderName = loaderNameForServer(server.modLoader);
			if (loaderName) loader = loaderName;
		}
	});

	function loaderNameForServer(loader: number): string {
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

	function indexerLabel(idx: ModIndexer): string {
		switch (idx) {
			case ModIndexer.MODRINTH:
				return 'Modrinth';
			case ModIndexer.CURSEFORGE:
				return 'CurseForge';
			default:
				return 'Unknown';
		}
	}

	async function runSearch() {
		loading = true;
		results = [];
		pickedProjectId = '';
		pickedVersionId = '';
		versions = [];
		try {
			const resp = await rpcClient.mod.searchMods({
				serverId: server.id,
				indexer,
				query,
				gameVersion: server.mcVersion || gameVersion,
				loader,
				page: page,
				pageSize: 25
			});
			results = (resp.results || []).map((r) => ({
				projectId: r.projectId,
				slug: r.slug,
				title: r.title,
				description: r.description,
				author: r.author,
				iconUrl: r.iconUrl,
				downloads: r.downloads,
				pageUrl: r.pageUrl
			}));
			total = resp.total;
		} catch (err) {
			notify.error('Search failed');
			console.error(err);
		} finally {
			loading = false;
		}
	}

	async function pickProject(projectId: string, title: string) {
		pickedProjectId = projectId;
		pickedProjectTitle = title;
		pickedVersionId = '';
		fileNameOverride = '';
		loadingVersions = true;
		try {
			const resp = await rpcClient.mod.getModVersions({
				serverId: server.id,
				indexer,
				projectId,
				gameVersion: server.mcVersion || gameVersion,
				loader
			});
			versions = (resp.versions || []).map((v) => ({
				versionId: v.versionId,
				displayName: v.displayName,
				versionNumber: v.versionNumber,
				releaseType: v.releaseType,
				fileDate: v.fileDate,
				downloads: v.downloads,
				fileName: v.fileName
			}));
		} catch (err) {
			notify.error('Could not load versions');
			console.error(err);
		} finally {
			loadingVersions = false;
		}
	}

	async function install() {
		if (!pickedProjectId || !pickedVersionId) return;
		installing = true;
		try {
			await rpcClient.mod.installModFromIndexer({
				serverId: server.id,
				indexer,
				projectId: pickedProjectId,
				versionId: pickedVersionId,
				fileName: fileNameOverride
			});
			notify.success(`Installed ${pickedProjectTitle}`);
			onInstalled?.();
			onClose();
		} catch (err) {
			notify.error('Install failed');
			console.error(err);
		} finally {
			installing = false;
		}
	}

	function onSearchKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			page = 1;
			runSearch();
		}
	}

	let canInstall = $derived(!!pickedProjectId && !!pickedVersionId && !installing);
</script>

<Dialog
	{open}
	onOpenChange={(o) => {
		if (!o) onClose();
	}}
>
	<DialogContent class="max-h-[90vh] max-w-3xl overflow-y-auto">
		<DialogHeader>
			<DialogTitle>Add mod</DialogTitle>
			<DialogDescription>
				Search a mod indexer and pick a version to install into {server.name}.
			</DialogDescription>
		</DialogHeader>

		<div class="flex gap-1.5">
			<button
				type="button"
				class="flex-1 rounded-md border px-3 py-2 text-sm transition-colors {indexer ===
				ModIndexer.MODRINTH
					? 'border-primary bg-primary/5 text-foreground'
					: 'hover:bg-accent/40 text-muted-foreground'}"
				onclick={() => {
					indexer = ModIndexer.MODRINTH;
					page = 1;
					if (pickedProjectId) {
						pickedProjectId = '';
						pickedVersionId = '';
						versions = [];
					}
					if (query || results.length > 0) runSearch();
				}}
			>
				Modrinth
			</button>
			<button
				type="button"
				class="flex-1 rounded-md border px-3 py-2 text-sm transition-colors {indexer ===
				ModIndexer.CURSEFORGE
					? 'border-primary bg-primary/5 text-foreground'
					: 'hover:bg-accent/40 text-muted-foreground'}"
				onclick={() => {
					indexer = ModIndexer.CURSEFORGE;
					page = 1;
					if (pickedProjectId) {
						pickedProjectId = '';
						pickedVersionId = '';
						versions = [];
					}
					if (query || results.length > 0) runSearch();
				}}
			>
				CurseForge
			</button>
		</div>

		<div class="flex gap-2">
			<div class="relative flex-1">
				<Search
					class="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
				/>
				<Input
					class="h-9 pl-8"
					placeholder={`Search ${indexerLabel(indexer)} mods...`}
					bind:value={query}
					onkeydown={onSearchKeydown}
				/>
			</div>
			<Button size="sm" onclick={runSearch} disabled={loading}>
				{#if loading}
					<Loader2 class="size-4 animate-spin" />
				{:else}
					<Search class="size-4" />
				{/if}
				Search
			</Button>
		</div>

		<p class="text-[11px] text-muted-foreground">
			Filtering by MC {server.mcVersion || 'any version'} and {loader || 'any loader'}.
			{total > 0 ? `${total} results` : ''}
		</p>

		{#if loading}
			<div class="flex items-center justify-center py-6 text-sm text-muted-foreground">
				<Loader2 class="mr-2 size-4 animate-spin" />Searching {indexerLabel(indexer)}...
			</div>
		{:else if results.length === 0}
			<div class="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground">
				{query || total > 0
					? 'No projects matched. Try a different query.'
					: `Type a query and press Search to look up ${indexerLabel(indexer)} mods.`}
			</div>
		{:else}
			<div class="max-h-72 space-y-1.5 overflow-y-auto pr-1">
				{#each results as r (r.projectId)}
					<button
						type="button"
						class="flex w-full items-start gap-3 rounded-md border p-2 text-left transition-colors hover:bg-accent/40 {pickedProjectId ===
						r.projectId
							? 'border-primary bg-primary/5'
							: ''}"
						onclick={() => pickProject(r.projectId, r.title)}
					>
						{#if r.iconUrl}
							<img
								src={r.iconUrl}
								alt=""
								class="size-10 shrink-0 rounded-md border object-cover"
							/>
						{:else}
							<div
								class="flex size-10 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground"
							>
								<Package class="size-5" />
							</div>
						{/if}
						<div class="min-w-0 flex-1">
							<div class="flex items-center gap-1.5">
								<h4 class="truncate text-sm font-medium">{r.title}</h4>
								{#if r.pageUrl}
									<a
										href={r.pageUrl}
										target="_blank"
										rel="noopener noreferrer"
										class="text-muted-foreground hover:text-foreground"
										onclick={(e) => e.stopPropagation()}
									>
										<ExternalLink class="size-3.5" />
									</a>
								{/if}
							</div>
							<p class="line-clamp-2 text-xs text-muted-foreground">{r.description}</p>
							<div class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
								{#if r.author}
									<span>{r.author}</span>
								{/if}
								<span>·</span>
								<span>{r.downloads.toLocaleString()} downloads</span>
							</div>
						</div>
					</button>
				{/each}
			</div>
			{#if total > results.length}
				<div class="flex items-center justify-between text-xs">
					<Button
						variant="outline"
						size="sm"
						disabled={page <= 1}
						onclick={() => {
							page = Math.max(1, page - 1);
							runSearch();
						}}
					>
						Previous
					</Button>
					<span class="text-muted-foreground">Page {page}</span>
					<Button
						variant="outline"
						size="sm"
						disabled={results.length < 25}
						onclick={() => {
							page = page + 1;
							runSearch();
						}}
					>
						Next
					</Button>
				</div>
			{/if}
		{/if}

		{#if pickedProjectId}
			<div class="space-y-2 border-t pt-4">
				<div class="flex items-center gap-2">
					<Label class="text-xs">Version</Label>
					<span class="text-xs text-muted-foreground">— {pickedProjectTitle}</span>
				</div>
				{#if loadingVersions}
					<div class="flex items-center gap-2 py-2 text-sm text-muted-foreground">
						<Loader2 class="size-4 animate-spin" />Loading versions...
					</div>
				{:else}
					<Select
						type="single"
						value={pickedVersionId}
						onValueChange={(v: string | undefined) => {
							pickedVersionId = v || '';
							const vobj = versions.find((x) => x.versionId === pickedVersionId);
							fileNameOverride = vobj?.fileName || '';
						}}
					>
						<SelectTrigger class="h-9 w-full">
							<span class="truncate">
								{pickedVersionId
									? (() => {
											const v = versions.find((x) => x.versionId === pickedVersionId);
											if (!v) return 'Select a version';
											return `${v.versionNumber}${
												v.releaseType && v.releaseType !== ReleaseType.RELEASE
													? ` (${enumLabel(ReleaseTypeSchema, v.releaseType)})`
													: ''
											} · ${v.downloads.toLocaleString()} dl`;
										})()
									: versions.length > 0
										? 'Select a version'
										: 'No versions match'}
							</span>
						</SelectTrigger>
						<SelectContent>
							{#each versions as v (v.versionId)}
								<SelectItem value={v.versionId}>
									{v.versionNumber}
									{#if v.releaseType && v.releaseType !== ReleaseType.RELEASE}
										({enumLabel(ReleaseTypeSchema, v.releaseType)})
									{/if}
									· {v.fileDate ? formatDate(v.fileDate) : 'no date'} ·
									{v.downloads.toLocaleString()} dl
								</SelectItem>
							{/each}
						</SelectContent>
					</Select>
				{/if}
			</div>
		{/if}

		<DialogFooter>
			<Button variant="outline" onclick={onClose} disabled={installing}>Cancel</Button>
			<Button onclick={install} disabled={!canInstall}>
				{#if installing}
					<Loader2 class="size-4 animate-spin" />
				{:else}
					<Download class="size-4" />
				{/if}
				Install
			</Button>
		</DialogFooter>
	</DialogContent>
</Dialog>
