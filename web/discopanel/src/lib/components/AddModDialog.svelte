<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Badge } from '$lib/components/ui/badge';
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
	import { Popover, PopoverContent, PopoverTrigger } from '$lib/components/ui/popover';
	import {
		Loader2,
		Search,
		Package,
		Download,
		ExternalLink,
		Check,
		Plus,
		AlertTriangle,
		Trash2,
		RefreshCw,
		ChevronDown,
		Minimize2
	} from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import {
		ReleaseType,
		ReleaseTypeSchema,
		type Mod,
		type Server
	} from '$lib/proto/discopanel/v1/storage_pb';
	import { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';
	import { enumLabel } from '$lib/proto-meta';
	import { formatDate } from '$lib/utils/time';
	import type { Timestamp } from '@bufbuild/protobuf/wkt';
	import { untrack } from 'svelte';

	interface Props {
		open: boolean;
		server: Server;
		// Already-installed mods. Used to decide whether a queued mod's
		// required dependency still needs installing.
		installedMods?: Mod[];
		onClose: () => void;
		onInstalled?: () => void;
	}

	let { open, server, installedMods = [], onClose, onInstalled }: Props = $props();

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
		fileDate?: Timestamp;
		downloads: number;
		fileName: string;
		hash?: string;
		gameVersions: string[];
		loaders: string[];
		// Project ids the version declares as dependencies. The wire
		// shape is just the id list — required/optional distinction
		// is not exposed to the frontend right now.
		dependencies: string[];
	};

	type QueuedMod = {
		indexer: ModIndexer;
		projectId: string;
		title: string;
		iconUrl: string;
		versionId: string;
		versionNumber: string;
		releaseType: ReleaseType;
		fileName: string;
		dependencies: string[];
	};

	let indexer = $state<ModIndexer>(ModIndexer.MODRINTH);
	let query = $state('');
	let page = $state(1);
	let total = $state(0);
	let loading = $state(false);
	let results = $state<SearchHit[]>([]);
	let loadingVersionFor = $state<string>('');
	// projectId -> versions cache so the version picker can re-open quickly
	let versionsByProject = $state<Record<string, VersionHit[]>>({});
	let queue = $state<QueuedMod[]>([]);
	let installing = $state(false);
	let installDone = $state(0);
	let installCurrent = $state('');
	let showReview = $state(false);

	let installedProjectIds = $derived(
		new Set(installedMods.map((m) => m.sourceProjectId).filter((s): s is string => !!s))
	);
	// Map of installed project id -> the current source version id, so
	// we can tell the user "you have v1 installed, this row offers v2"
	// in the search results. Mods without a tracked project (manual
	// uploads) won't appear here.
	let installedVersionByProject = $derived(
		new Map(
			installedMods
				.filter((m) => !!m.sourceProjectId)
				.map((m) => [m.sourceProjectId as string, m.sourceVersionId || ''])
		)
	);
	let serverLoaderName = $derived(loaderNameForServer(server.modLoader));

	// Pre-populate the first page when the dialog opens. The runSearch
	// call reads the server prop, so we untrack it: the parent page
	// polls getServer every 5s and we don't want that to refire the
	// search and clobber whatever the user is browsing.
	$effect(() => {
		if (open) {
			untrack(() => runSearch());
		} else {
			// Reset on close
			results = [];
			queue = [];
			versionsByProject = {};
			page = 1;
			query = '';
			total = 0;
			showReview = false;
			installing = false;
			installDone = 0;
			installCurrent = '';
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

	function isCompatible(v: VersionHit): boolean {
		const mc = server.mcVersion || '';
		const loader = serverLoaderName;
		if (mc && v.gameVersions.length > 0 && !v.gameVersions.includes(mc)) return false;
		if (loader && v.loaders.length > 0 && !v.loaders.includes(loader)) return false;
		return true;
	}

	// Picks the latest stable version that matches the server's
	// MC version + loader. Falls back to the latest compatible beta /
	// alpha, then the newest version overall if nothing else fits.
	function pickDefaultVersion(versions: VersionHit[]): VersionHit | null {
		const compatible = versions.filter(isCompatible);
		const order: ReleaseType[] = [ReleaseType.RELEASE, ReleaseType.BETA, ReleaseType.ALPHA];
		for (const rt of order) {
			const match = compatible.find((v) => v.releaseType === rt);
			if (match) return match;
		}
		return compatible[0] ?? versions[0] ?? null;
	}

	async function runSearch() {
		loading = true;
		results = [];
		try {
			const resp = await rpcClient.mod.searchMods({
				serverId: server.id,
				indexer,
				query,
				gameVersion: server.mcVersion || '',
				loader: serverLoaderName,
				page,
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

	function onSearchKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			page = 1;
			runSearch();
		}
	}

	async function fetchVersions(projectId: string): Promise<VersionHit[]> {
		if (versionsByProject[projectId]) return versionsByProject[projectId];
		const resp = await rpcClient.mod.getModVersions({
			serverId: server.id,
			indexer,
			projectId,
			gameVersion: server.mcVersion || '',
			loader: serverLoaderName
		});
		const versions = (resp.versions || []).map((v) => ({
			versionId: v.versionId,
			displayName: v.displayName,
			versionNumber: v.versionNumber,
			releaseType: v.releaseType,
			fileDate: v.fileDate as Timestamp | undefined,
			downloads: v.downloads,
			fileName: v.fileName,
			hash: v.hash,
			gameVersions: v.gameVersions || [],
			loaders: v.loaders || [],
			dependencies: v.dependencies || []
		}));
		versionsByProject = { ...versionsByProject, [projectId]: versions };
		return versions;
	}

	async function addToQueue(project: SearchHit) {
		if (queue.find((q) => q.projectId === project.projectId)) {
			notify.info(`${project.title} is already in the list`);
			return;
		}
		loadingVersionFor = project.projectId;
		try {
			const versions = await fetchVersions(project.projectId);
			const picked = pickDefaultVersion(versions);
			if (!picked) {
				notify.warning(`${project.title} has no downloadable versions`);
				return;
			}
			queue = [
				...queue,
				{
					indexer,
					projectId: project.projectId,
					title: project.title,
					iconUrl: project.iconUrl,
					versionId: picked.versionId,
					versionNumber: picked.versionNumber,
					releaseType: picked.releaseType,
					fileName: picked.fileName,
					dependencies: picked.dependencies
				}
			];
		} catch (err) {
			notify.error(`Could not queue ${project.title}`);
			console.error(err);
		} finally {
			loadingVersionFor = '';
		}
	}

	function removeFromQueue(projectId: string) {
		queue = queue.filter((q) => q.projectId !== projectId);
	}

	function inQueue(projectId: string): boolean {
		return queue.some((q) => q.projectId === projectId);
	}

	// Computes the deps for a queued mod that the queue + installed
	// set does not yet cover. Used to render the warning hint on each
	// queue item and the "N missing deps" summary. The wire shape only
	// carries project ids, so we cannot tell required from optional.
	function missingDepsFor(m: QueuedMod): string[] {
		return m.dependencies.filter(
			(pid) => !inQueue(pid) && !installedProjectIds.has(pid)
		);
	}

	let totalMissingDeps = $derived(
		queue.reduce((acc, m) => acc + missingDepsFor(m).length, 0)
	);

	async function changeVersionInQueue(projectId: string, versionId: string) {
		const versions = versionsByProject[projectId] || (await fetchVersions(projectId));
		const picked = versions.find((v) => v.versionId === versionId);
		if (!picked) return;
		queue = queue.map((q) =>
			q.projectId === projectId
				? {
						...q,
						versionId: picked.versionId,
						versionNumber: picked.versionNumber,
						releaseType: picked.releaseType,
						fileName: picked.fileName,
						dependencies: picked.dependencies
					}
				: q
		);
	}

	// When the user clicks "Minimize" the dialog body stays mounted but
	// the bulk-install UI collapses into a floating toast. The user can
	// keep browsing the rest of the panel while downloads run in the
	// background. Click the toast to bring the full view back.
	let minimized = $state(false);
	let failedInstalls = $state<string[]>([]);
	let inFlight = $state<string[]>([]);

	async function installOne(m: QueuedMod): Promise<boolean> {
		inFlight = [...inFlight, m.projectId];
		try {
			await rpcClient.mod.installModFromIndexer({
				serverId: server.id,
				indexer: m.indexer,
				projectId: m.projectId,
				versionId: m.versionId
			});
			return true;
		} catch (err) {
			console.error(err);
			return false;
		} finally {
			inFlight = inFlight.filter((id) => id !== m.projectId);
		}
	}

	async function installAll() {
		if (queue.length === 0) return;
		installing = true;
		installDone = 0;
		failedInstalls = [];
		inFlight = [];
		// Bounded worker pool so we don't slam the indexer. Four is
		// well within CurseForge / Modrinth per-second rate limits.
		const concurrency = 4;
		let cursor = 0;
		const next = async (): Promise<void> => {
			while (cursor < queue.length) {
				const i = cursor++;
				const m = queue[i];
				installCurrent = m.title;
				const ok = await installOne(m);
				if (ok) installDone++;
				else failedInstalls = [...failedInstalls, m.title];
			}
		};
		await Promise.all(Array.from({ length: Math.min(concurrency, queue.length) }, () => next()));
		installing = false;
		installCurrent = '';
		if (failedInstalls.length === 0) {
			notify.success(`Installed ${installDone} of ${queue.length} mods`);
		} else {
			notify.warning(
				`Installed ${installDone}, ${failedInstalls.length} failed: ${failedInstalls.join(', ')}`
			);
		}
		onInstalled?.();
		if (minimized) {
			minimized = false;
		}
		onClose();
	}

	function totalPages() {
		return Math.max(1, Math.ceil(total / 25));
	}
</script>

<Dialog
	{open}
	onOpenChange={(o) => {
		if (!o) onClose();
	}}
>
	<DialogContent
		class="max-h-[90vh] w-full max-w-[min(1500px,calc(100vw-2rem))]! overflow-hidden"
	>
		<DialogHeader>
			<DialogTitle>Add mods</DialogTitle>
			<DialogDescription>
				Browse {indexerLabel(indexer)} for {server.name}. Selected mods install in one
				batch on confirm.
			</DialogDescription>
		</DialogHeader>

		<div
		class="grid grid-cols-1 gap-4 overflow-hidden transition-all duration-200 {minimized
			? 'h-12'
			: 'h-[78vh] lg:grid-cols-[1fr_340px]'}"
	>
		{#if minimized}
			<div class="flex items-center justify-between gap-3 px-1">
					<div class="flex min-w-0 items-center gap-2">
						<Loader2 class="size-4 shrink-0 animate-spin text-status-busy" />
						<p class="truncate text-sm">
							Installing in background — {installDone}/{queue.length}
							{#if installCurrent}· {installCurrent}{/if}
						</p>
					</div>
					<Button
						variant="outline"
						size="sm"
						onclick={() => (minimized = false)}
					>
						Restore
					</Button>
				</div>
			{:else}
			<!-- Browse pane -->
			<div class="flex min-h-0 flex-col gap-3 overflow-hidden">
			<!-- Browse pane -->
			<div class="flex min-h-0 flex-col gap-3 overflow-hidden">
				<div class="flex gap-1.5">
					<button
						type="button"
						class="flex-1 rounded-md border px-3 py-2 text-sm transition-colors {indexer ===
						ModIndexer.MODRINTH
							? 'border-primary bg-primary/5 text-foreground'
							: 'hover:bg-accent/40 text-muted-foreground'}"
						onclick={() => {
							if (indexer === ModIndexer.MODRINTH) return;
							indexer = ModIndexer.MODRINTH;
							page = 1;
							runSearch();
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
							if (indexer === ModIndexer.CURSEFORGE) return;
							indexer = ModIndexer.CURSEFORGE;
							page = 1;
							runSearch();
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
					Filtering by MC {server.mcVersion || 'any version'} and
					{serverLoaderName || 'any loader'}. {total > 0 ? `${total} results` : ''}
				</p>

				<div class="min-h-0 flex-1 overflow-y-auto pr-1">
					{#if loading}
						<div
							class="flex h-full items-center justify-center text-sm text-muted-foreground"
						>
							<Loader2 class="mr-2 size-4 animate-spin" />Searching
							{indexerLabel(indexer)}...
						</div>
					{:else if results.length === 0}
						<div
							class="flex h-full items-center justify-center rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground"
						>
							{query
								? 'No projects matched. Try a different query.'
								: `No ${indexerLabel(indexer)} mods to show yet.`}
						</div>
					{:else}
						<div class="space-y-1.5">
							{#each results as r (r.projectId)}
								{@const queued = inQueue(r.projectId)}
								{@const loadingThis = loadingVersionFor === r.projectId}
								{@const installedVersion = installedVersionByProject.get(r.projectId)}
								{@const alreadyInstalled = installedVersion !== undefined}
								<div
									class="flex items-start gap-3 rounded-md border p-2 transition-colors hover:bg-accent/40 {queued
										? 'border-primary/40 bg-primary/5'
										: ''} {alreadyInstalled
										? 'border-dashed bg-muted/20 opacity-60'
										: ''}"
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
										<div class="flex flex-wrap items-center gap-1.5">
											<h4 class="truncate text-sm font-medium">{r.title}</h4>
											{#if r.pageUrl}
												<a
													href={r.pageUrl}
													target="_blank"
													rel="noopener noreferrer"
													class="text-muted-foreground hover:text-foreground"
												>
													<ExternalLink class="size-3.5" />
												</a>
											{/if}
											{#if alreadyInstalled}
												<Badge variant="secondary" class="text-[10px]">installed</Badge>
											{/if}
										</div>
										<p class="line-clamp-2 text-xs text-muted-foreground">
											{r.description}
										</p>
										<div
											class="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground"
										>
											{#if r.author}
												<span>{r.author}</span>
												<span>·</span>
											{/if}
											<span>{r.downloads.toLocaleString()} downloads</span>
										</div>
									</div>
									<Button
										size="sm"
										variant={queued ? 'outline' : alreadyInstalled ? 'outline' : 'default'}
										disabled={loadingThis}
										onclick={() => addToQueue(r)}
									>
										{#if loadingThis}
											<Loader2 class="size-4 animate-spin" />
										{:else if queued}
											<Check class="size-4" />
											Added
										{:else if alreadyInstalled}
											<RefreshCw class="size-4" />
											Re-add
										{:else}
											<Plus class="size-4" />
											Add
										{/if}
									</Button>
								</div>
							{/each}
						</div>
					{/if}
				</div>

				<div class="flex items-center justify-between border-t pt-2 text-xs">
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
					<span class="text-muted-foreground">Page {page} of {totalPages()}</span>
					<Button
						variant="outline"
						size="sm"
						disabled={page >= totalPages()}
						onclick={() => {
							page = page + 1;
							runSearch();
						}}
					>
						Next
					</Button>
				</div>
			</div>

			<!-- Queue pane -->
			<div
				class="flex min-h-0 flex-col rounded-lg border bg-muted/20"
			>
				<div class="flex items-center justify-between border-b px-3 py-2">
					<h4 class="text-sm font-semibold">Install list</h4>
					<Badge variant="secondary">{queue.length}</Badge>
				</div>
				<div class="min-h-0 flex-1 overflow-y-auto p-2">
					{#if queue.length === 0}
						<div
							class="flex h-full items-center justify-center px-4 text-center text-sm text-muted-foreground"
						>
							Pick mods from the left to queue them here. The list installs in one
							batch on confirm.
						</div>
					{:else}
						<ul class="space-y-2">
							{#each queue as m (m.projectId)}
								{@const versions = versionsByProject[m.projectId] || []}
								{@const missing = missingDepsFor(m)}
								<li class="rounded-md border bg-card p-2">
									<div class="flex items-start gap-2">
										{#if m.iconUrl}
											<img
												src={m.iconUrl}
												alt=""
												class="size-8 shrink-0 rounded border object-cover"
											/>
										{:else}
											<div
												class="flex size-8 shrink-0 items-center justify-center rounded border bg-muted/40 text-muted-foreground"
											>
												<Package class="size-4" />
											</div>
										{/if}
										<div class="min-w-0 flex-1">
											<div class="flex items-center gap-1.5">
												<span class="truncate text-sm font-medium">{m.title}</span>
												<Badge
													variant={m.releaseType === ReleaseType.RELEASE
														? 'default'
														: 'outline'}
													class="text-[10px]"
												>
													{m.versionNumber}
												</Badge>
											</div>
											{#if versions.length > 0}
												<Select
													type="single"
													value={m.versionId}
													onValueChange={(v: string | undefined) => {
														if (v) changeVersionInQueue(m.projectId, v);
													}}
												>
													<SelectTrigger class="mt-1 h-7 w-full text-xs">
														<span class="truncate">
															{m.versionNumber}
															{#if m.releaseType && m.releaseType !== ReleaseType.RELEASE}
																({enumLabel(ReleaseTypeSchema, m.releaseType)})
															{/if}
														</span>
													</SelectTrigger>
													<SelectContent>
														{#each versions as v (v.versionId)}
															{@const compat = isCompatible(v)}
															<SelectItem value={v.versionId}>
																<span class={compat ? '' : 'text-muted-foreground'}>
																	{v.versionNumber}
																	{#if v.releaseType && v.releaseType !== ReleaseType.RELEASE}
																		({enumLabel(ReleaseTypeSchema, v.releaseType)})
																	{/if}
																	{#if !compat}
																		· incompatible
																	{/if}
																</span>
															</SelectItem>
														{/each}
													</SelectContent>
												</Select>
											{/if}
											{#if missing.length > 0}
												<Popover>
													<PopoverTrigger>
														<button
															type="button"
															class="mt-1.5 inline-flex items-center gap-1 rounded border border-status-busy/30 bg-status-busy/5 px-2 py-0.5 text-[11px] text-status-busy hover:bg-status-busy/10"
															title="Click to see which dependencies are missing"
														>
															<AlertTriangle class="size-3" />
															<span
																>{missing.length}
																{missing.length === 1 ? ' dep' : ' deps'} missing</span
															>
															<ChevronDown class="size-3" />
														</button>
													</PopoverTrigger>
													<PopoverContent class="w-72 p-2" align="start">
														<p
															class="px-2 py-1.5 text-[11px] text-muted-foreground"
														>
															Required dependencies this mod declares that are not
															in your install list or already installed. Add them
															from the search above.
														</p>
														<ul class="space-y-0.5">
															{#each missing as depId (depId)}
																<li>
																	<button
																		type="button"
																		class="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-xs hover:bg-accent/40"
																		onclick={() => {
																			query = depId;
																			page = 1;
																			runSearch();
																		}}
																		title="Search for this project"
																	>
																		<Search class="size-3 shrink-0 text-muted-foreground" />
																		<span
																			class="truncate font-mono text-[11px]"
																		>{depId}</span
																		>
																	</button>
																</li>
															{/each}
														</ul>
													</PopoverContent>
												</Popover>
											{/if}
										</div>
										<Button
											size="icon"
											variant="ghost"
											class="size-7 shrink-0 text-muted-foreground hover:text-status-danger"
											onclick={() => removeFromQueue(m.projectId)}
											title="Remove from list"
										>
											<Trash2 class="size-3.5" />
										</Button>
									</div>
								</li>
							{/each}
						</ul>
					{/if}
				</div>
				<div class="border-t p-2">
					{#if totalMissingDeps > 0}
						<p
							class="mb-2 flex items-center gap-1.5 text-[11px] text-status-busy"
						>
							<AlertTriangle class="size-3" />
							{totalMissingDeps} required
							{totalMissingDeps === 1 ? 'dependency' : 'dependencies'} not in this list
							and not yet installed.
						</p>
					{/if}
					<div class="flex gap-2">
						<Button
							class="flex-1"
							disabled={queue.length === 0 || installing}
							onclick={installAll}
						>
							{#if installing}
								<Loader2 class="size-4 animate-spin" />
								Installing {installDone}/{queue.length}
								{#if installCurrent}— {installCurrent}{/if}
							{:else}
								<Download class="size-4" />
								Review and Install ({queue.length})
							{/if}
						</Button>
						{#if installing && !minimized}
							<Button
								variant="outline"
								size="icon"
								title="Minimize — runs in the background, click the toast to bring this back"
								onclick={() => (minimized = true)}
							>
								<Minimize2 class="size-4" />
							</Button>
						{/if}
					</div>
				</div>
			</div>
		</div>
			{/if}
	</div>
	</DialogContent>
</Dialog>

{#if minimized}
	<button
		type="button"
		class="fixed bottom-4 right-4 z-50 flex items-center gap-3 rounded-lg border bg-card px-3 py-2 shadow-lg transition-colors hover:bg-accent/40"
		onclick={() => (minimized = false)}
		title="Click to bring the install dialog back"
	>
		<Loader2 class="size-4 shrink-0 animate-spin text-status-busy" />
		<div class="text-left">
			<p class="text-sm font-medium">
				Installing {installDone}/{queue.length}
			</p>
			<p class="text-[11px] text-muted-foreground">
				{#if installCurrent}
					Now: {installCurrent}
				{:else}
					&nbsp;
				{/if}
			</p>
		</div>
		<div class="ml-2 h-1.5 w-24 overflow-hidden rounded-full bg-muted">
			<div
				class="h-full bg-status-busy transition-all"
				style="width: {queue.length > 0 ? (installDone / queue.length) * 100 : 0}%"
			></div>
		</div>
	</button>
{/if}
