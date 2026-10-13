<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Progress } from '$lib/components/ui/progress';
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
		Minimize2,
		PlusCircle,
		History
	} from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import { modInstall, type ModInstallItem } from '$lib/stores/mod-install.svelte';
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
		dependencies: string[];
		gameVersions: string[];
		loaders: string[];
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
		// Latest status from the shared install store. undefined =
		// not yet started. Drives the per-row progress bar.
		installStatus?: ModInstallItem['status'];
	};

	let indexer = $state<ModIndexer>(ModIndexer.MODRINTH);
	let query = $state('');
	let page = $state(1);
	let total = $state(0);
	let loading = $state(false);
	let results = $state<SearchHit[]>([]);
	let loadingVersionFor = $state<string>('');
	let versionsByProject = $state<Record<string, VersionHit[]>>({});
	let queue = $state<QueuedMod[]>([]);
	let showReview = $state(false);
	let minimized = $state(false);

	// Cache of projectId -> { title, iconUrl } so the dep popover can
	// show real names instead of 'eXts2L7r'. undefined = not loaded.
	// null = confirmed not found. Filled in lazily as popovers open.
	let depProjects = $state<Record<string, { title: string; iconUrl: string; slug: string } | null | undefined>>({});
	let loadingDepsFor = $state<string>('');

	// Subscribe to the shared install store so the per-mod status + the
	// toast stay in sync even after the dialog unmounts.
	let installState = $derived(modInstall);

	let installedProjectIds = $derived(
		new Set(installedMods.map((m) => m.sourceProjectId).filter((s): s is string => !!s))
	);
	let installedVersionByProject = $derived(
		new Map(
			installedMods
				.filter((m) => !!m.sourceProjectId)
				.map((m) => [m.sourceProjectId as string, m.sourceVersionId || ''])
		)
	);
	let serverLoaderName = $derived(loaderNameForServer(server.modLoader));

	// Group the queue into "still to install" vs "already done / failed"
	// so the per-row progress is visible at a glance and the dialog
	// body stays compact as items complete.
	let pendingQueue = $derived(queue.filter((m) => m.installStatus !== 'done' && m.installStatus !== 'failed'));
	let doneQueue = $derived(queue.filter((m) => m.installStatus === 'done' || m.installStatus === 'failed'));

	$effect(() => {
		if (open) {
			untrack(() => runSearch());
		} else {
			results = [];
			queue = [];
			versionsByProject = {};
			page = 1;
			query = '';
			total = 0;
			showReview = false;
			minimized = false;
		}
	});

	// The install store outlives the dialog. When the store goes from
	// busy -> idle, the dialog may have been closed mid-install; make
	// sure the parent list reloads so the user sees the new files.
	$effect(() => {
		if (installState.active) return;
		if (installState.items.length === 0) return;
		// install just finished
		if (installState.total > 0) {
			onInstalled?.();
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
			dependencies: v.dependencies || [],
			gameVersions: v.gameVersions || [],
			loaders: v.loaders || []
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
			// Eagerly resolve dep names in the background so the popover
			// is useful the moment the user opens it.
			resolveDepProjects(picked.dependencies);
		} catch (err) {
			notify.error(`Could not queue ${project.title}`);
			console.error(err);
		} finally {
			loadingVersionFor = '';
		}
	}

	// Add a dependency to the queue as a standalone item. Fetches the
	// dep project, picks the latest stable version, and adds it.
	async function addDepToQueue(depProjectId: string, fromIndexer: ModIndexer) {
		if (queue.find((q) => q.projectId === depProjectId)) {
			notify.info('Already in the list');
			return;
		}
		loadingVersionFor = depProjectId;
		try {
			// Use the saved project name if we resolved it, else the id
			const name = depProjects[depProjectId]?.title || depProjectId;
			const resp = await rpcClient.mod.getModVersions({
				serverId: server.id,
				indexer: fromIndexer,
				projectId: depProjectId,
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
				dependencies: v.dependencies || [],
				gameVersions: v.gameVersions || [],
				loaders: v.loaders || []
			}));
			const picked = pickDefaultVersion(versions);
			if (!picked) {
				notify.warning(`${name} has no downloadable versions`);
				return;
			}
			queue = [
				...queue,
				{
					indexer: fromIndexer,
					projectId: depProjectId,
					title: name,
					iconUrl: depProjects[depProjectId]?.iconUrl || '',
					versionId: picked.versionId,
					versionNumber: picked.versionNumber,
					releaseType: picked.releaseType,
					fileName: picked.fileName,
					dependencies: picked.dependencies
				}
			];
			notify.success(`Added ${name}`);
		} catch (err) {
			notify.error('Could not add dependency');
			console.error(err);
		} finally {
			loadingVersionFor = '';
		}
	}

	// Fetches the project info for every dependency id that the user has
	// not seen yet. Skips ids already covered by the queue or the
	// installed set. Runs in parallel; safe to call repeatedly.
	async function resolveDepProjects(ids: string[]) {
		const toFetch: string[] = [];
		for (const id of ids) {
			if (depProjects[id] !== undefined) continue;
			// Always resolve, even when the dep is already in the queue
			// or installed. The cache lookup above is enough; we just
			// want the human-readable name everywhere the id shows up.
			toFetch.push(id);
		}
		if (toFetch.length === 0) return;
		loadingDepsFor = toFetch.join(',');
		try {
			const results = await Promise.all(
				toFetch.map((id) =>
					rpcClient.mod
						.getProject({ serverId: server.id, indexer, projectId: id })
						.catch(() => null)
				)
			);
			const updates: Record<string, { title: string; iconUrl: string; slug: string } | null> = {};
			for (let i = 0; i < toFetch.length; i++) {
				const id = toFetch[i];
				const r = results[i];
				if (r?.project) {
					updates[id] = {
						title: r.project.title,
						iconUrl: r.project.iconUrl,
						slug: r.project.slug
					};
				} else {
					updates[id] = null;
				}
			}
			depProjects = { ...depProjects, ...updates };
		} finally {
			loadingDepsFor = '';
		}
	}

	function removeFromQueue(projectId: string) {
		queue = queue.filter((q) => q.projectId !== projectId);
	}

	function inQueue(projectId: string): boolean {
		return queue.some((q) => q.projectId === projectId);
	}

	// All deps for a queued mod, with each entry tagged as missing or
	// already satisfied (in the queue or on disk). Missing goes first.
	function classifiedDepsFor(m: QueuedMod) {
		const all = m.dependencies.map((id) => ({
			id,
			missing: !inQueue(id) && !installedProjectIds.has(id)
		}));
		const missing = all.filter((d) => d.missing);
		const satisfied = all.filter((d) => !d.missing);
		return [...missing, ...satisfied];
	}

	function missingDepsFor(m: QueuedMod): number {
		return m.dependencies.filter(
			(id) => !inQueue(id) && !installedProjectIds.has(id)
		).length;
	}

	let totalMissingDeps = $derived(
		queue.reduce((acc, m) => acc + missingDepsFor(m), 0)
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
		// Resolved dep ids may have changed; refresh them.
		resolveDepProjects(picked.dependencies);
	}

	async function installAll() {
		if (queue.length === 0) return;
		// Start the shared install so the per-page toast (rendered by
		// ModInstallToast mounted in server-mods.svelte) picks it up
		// even if the user closes this dialog mid-install.
		modInstall.start(
			queue.map((m) => ({
				projectId: m.projectId,
				title: m.title,
				indexer: m.indexer,
				versionId: m.versionId
			}))
		);
		// Bounded worker pool; well within CF/Modrinth per-second budgets.
		const concurrency = 4;
		let cursor = 0;
		const items = modInstall.items;
		const next = async (): Promise<void> => {
			while (cursor < items.length) {
				const i = cursor++;
				const m = items[i];
				modInstall.setStatus(m.projectId, 'installing');
				try {
					await rpcClient.mod.installModFromIndexer({
						serverId: server.id,
						indexer: m.indexer,
						projectId: m.projectId,
						versionId: m.versionId
					});
					modInstall.setStatus(m.projectId, 'done');
				} catch (err) {
					console.error(err);
					modInstall.setStatus(m.projectId, 'failed');
				}
			}
		};
		await Promise.all(
			Array.from({ length: Math.min(concurrency, items.length) }, () => next())
		);
		modInstall.finish();
		const failed = items.filter((m) => m.status === 'failed').length;
		const done = items.length - failed;
		if (failed === 0) {
			notify.success(`Installed ${done} of ${items.length} mods`);
		} else {
			notify.warning(
				`Installed ${done}, ${failed} failed: ${items
					.filter((m) => m.status === 'failed')
					.map((m) => m.title)
					.join(', ')}`
			);
		}
		minimized = false;
		onInstalled?.();
		onClose();
	}

	function totalPages() {
		return Math.max(1, Math.ceil(total / 25));
	}

	// Live view of the install state, mapped to our QueuedMod row so
	// the per-mod progress chip in the queue can react to the store
	// while the dialog is still open.
	function statusFor(projectId: string): ModInstallItem['status'] | undefined {
		const it = installState.items.find((i) => i.projectId === projectId);
		return it?.status;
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
							Installing in background — {installState.done}/{installState.total}
							{#if installState.failed > 0}
								· {installState.failed} failed
							{/if}
						</p>
					</div>
					<Button variant="outline" size="sm" onclick={() => (minimized = false)}>
						Restore
					</Button>
				</div>
			{:else}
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
							<!-- "Installed" section: mods that already finished -->
							{#if doneQueue.length > 0}
								<div class="mb-2">
									<p
										class="mb-1 px-1 text-[10px] tracking-wider text-muted-foreground uppercase"
									>
										Installed ({doneQueue.length})
									</p>
									<ul class="space-y-1">
										{#each doneQueue as m (m.projectId)}
											{@const versions = versionsByProject[m.projectId] || []}
											{@const status = m.installStatus}
											<li
												class="rounded-md border bg-card/40 p-2 opacity-60"
											>
												<div class="flex items-start gap-2">
													{#if m.iconUrl}
														<img
															src={m.iconUrl}
															alt=""
															class="size-7 shrink-0 rounded border object-cover grayscale"
														/>
													{:else}
														<div
															class="flex size-7 shrink-0 items-center justify-center rounded border bg-muted/40 text-muted-foreground"
														>
															<Package class="size-3.5" />
														</div>
													{/if}
													<div class="min-w-0 flex-1">
														<div class="flex items-center gap-1.5">
															<span class="truncate text-xs font-medium">{m.title}</span>
															<Badge
																variant={m.releaseType === ReleaseType.RELEASE
																	? 'default'
																	: 'outline'}
																class="text-[10px]"
															>
																{m.versionNumber}
															</Badge>
														</div>
														<p
															class="mt-0.5 text-[10px] text-muted-foreground"
														>
															{status === 'failed' ? '✕ failed' : '✓ installed'}
														</p>
													</div>
												</div>
											</li>
										{/each}
									</ul>
								</div>
							{/if}
							<!-- "To install" section: queued mods that are still pending or running -->
							{#if pendingQueue.length > 0}
								{#if doneQueue.length > 0}
									<p
										class="mb-1 mt-2 px-1 text-[10px] tracking-wider text-muted-foreground uppercase"
									>
										To install ({pendingQueue.length})
									</p>
								{/if}
								<ul class="space-y-2">
									{#each pendingQueue as m (m.projectId)}
										{@const versions = versionsByProject[m.projectId] || []}
										{@const missing = missingDepsFor(m)}
										{@const allDeps = classifiedDepsFor(m)}
										{@const status = m.installStatus}
										{@const isInstalling = status === 'installing'}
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
														{#if status === 'installing'}
															<Loader2 class="size-3 animate-spin text-status-busy" />
														{/if}
													</div>
													{#if versions.length > 0}
														<Select
															type="single"
															value={m.versionId}
															onValueChange={(v: string | undefined) => {
																if (v) changeVersionInQueue(m.projectId, v);
															}}
															disabled={isInstalling}
														>
															<SelectTrigger
																class="mt-1 h-7 w-full text-xs"
																title="Change version"
															>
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
																			{#if !compat}· incompatible{/if}
																		</span>
																	</SelectItem>
																{/each}
															</SelectContent>
														</Select>
													{/if}
													{#if allDeps.length > 0}
														<Popover>
															<PopoverTrigger>
																<button
																	type="button"
																	class="mt-1.5 inline-flex items-center gap-1 rounded border px-2 py-0.5 text-[11px] transition-colors {missing > 0
																		? 'border-status-busy/30 bg-status-busy/5 text-status-busy hover:bg-status-busy/10'
																		: 'border-border bg-background text-muted-foreground hover:bg-accent/40'}"
																	title="Click to see this mod's dependencies"
																>
																	<AlertTriangle class="size-3" />
																	<span>
																				{missing} {missing === 1 ? 'dep' : 'deps'} missing
																			{#if allDeps.length > missing}
																					· {allDeps.length - missing} total
																				{/if}
																		</span>
																	<ChevronDown class="size-3" />
																</button>
															</PopoverTrigger>
															<PopoverContent class="w-80 p-2" align="start">
																<p
																	class="px-2 py-1.5 text-[11px] text-muted-foreground"
																>
																	{allDeps.length}
																	{allDeps.length === 1 ? ' dependency' : ' dependencies'} this
																	mod declares. Missing ones are at the top.
																</p>
																<ul class="space-y-0.5">
																	{#each allDeps as dep (dep.id)}
																		{@const meta = depProjects[dep.id]}
																		{@const name = meta?.title || dep.id}
																		{@const satisfied = !dep.missing}
																		{@const inQ = inQueue(dep.id)}
																		<li>
																			<div
																				class="flex items-center gap-1.5 rounded px-2 py-1 text-xs hover:bg-accent/40"
																			>
																				<button
																					type="button"
																					class="min-w-0 flex-1 truncate text-left {satisfied
																						? 'text-muted-foreground line-through'
																						: ''}"
																					title="Search for {name}"
																					onclick={() => {
																						query = name;
																						page = 1;
																						runSearch();
																					}}
																				>
																					{name}
																				</button>
																				{#if satisfied}
																					<Check class="size-3 shrink-0 text-status-ok" />
																				{:else if inQ}
																					<Check class="size-3 shrink-0 text-muted-foreground" />
																				{:else}
																					<Button
																						size="icon"
																						variant="ghost"
																						class="size-5 shrink-0"
																						title="Add {name} to the install list"
																						onclick={() => addDepToQueue(dep.id, m.indexer)}
																						disabled={loadingVersionFor === dep.id}
																					>
																						<PlusCircle class="size-3.5" />
																					</Button>
																				{/if}
																			</div>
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
													class="size-7 shrink-0 text-muted-foreground hover:text-status-danger disabled:opacity-30"
													onclick={() => removeFromQueue(m.projectId)}
													disabled={isInstalling}
													title="Remove from list"
												>
													<Trash2 class="size-3.5" />
												</Button>
											</div>
											<!-- Per-mod progress bar: visible while the install is in
											     flight, hidden when the mod is settled (done /
											     failed) because the row already shows the status
											     in the header. -->
											{#if isInstalling}
												<Progress value={undefined} class="mt-2 h-1 animate-pulse" />
											{/if}
										</li>
									{/each}
								</ul>
							{/if}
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
								disabled={pendingQueue.length === 0 || installState.active}
								onclick={installAll}
							>
								{#if installState.active}
									<Loader2 class="size-4 animate-spin" />
									Installing ({installState.done}/{installState.total})
								{:else}
									<Download class="size-4" />
									Review and Install ({pendingQueue.length})
								{/if}
							</Button>
							{#if installState.active && !minimized}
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
			{/if}
		</div>
	</DialogContent>
</Dialog>
