<script lang="ts">
	import { untrack } from 'svelte';
	import { SvelteMap, SvelteSet } from 'svelte/reactivity';
	import { resolve } from '$app/paths';
	import { debounce } from 'lodash-es';
	import { create } from '@bufbuild/protobuf';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Input } from '$lib/components/ui/input';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import { Progress } from '$lib/components/ui/progress';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
	import { Select, SelectContent, SelectItem, SelectTrigger } from '$lib/components/ui/select';
	import { Dialog, DialogContent } from '$lib/components/ui/dialog';
	import { EmptyState } from '$lib/components/app';
	import { rpcClient, rpcErrorMessage, silentCallOptions } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import { TONE_BADGE } from '$lib/server-status';
	import { formatBytes } from '$lib/utils';
	import { formatDate } from '$lib/utils/time';
	import {
		ModProvider,
		ReleaseType,
		type Server
	} from '$lib/proto/discopanel/v1/storage_pb';
	import {
		ModSearchSort,
		ModSelectionSchema,
		type CatalogMod,
		type CatalogModVersion,
		type GetModCatalogContextResponse,
		type ResolvedModInstall
	} from '$lib/proto/discopanel/v1/mod_pb';
	import {
		formatCompactCount,
		providerLabel,
		releaseLabel,
		releaseToneClass,
		restartHint
	} from './mod-helpers';
	import {
		AlertCircle,
		AlertTriangle,
		ArrowLeft,
		Check,
		CheckCircle2,
		Download,
		ExternalLink,
		Info,
		Loader2,
		Package,
		Plus,
		Search,
		Settings,
		Trash2,
		X,
		XCircle
	} from '@lucide/svelte';

	interface Props {
		open: boolean;
		server: Server;
		catalogContext: GetModCatalogContextResponse | null;
		onInstalled: () => Promise<void> | void;
	}

	interface CartItem {
		key: string;
		provider: ModProvider;
		projectId: string;
		name: string;
		versionId: string;
		versionNumber: string;
	}

	interface VersionOverride {
		versionId: string;
		versionNumber: string;
		fileName: string;
		fileSize: bigint;
		releaseType: ReleaseType;
	}

	interface InstallRowStatus {
		state: 'pending' | 'installing' | 'done' | 'error';
		error?: string;
	}

	let { open = $bindable(false), server, catalogContext, onInstalled }: Props = $props();

	const LOADER_OPTIONS = [
		{ value: '', label: 'Any loader' },
		{ value: 'fabric', label: 'Fabric' },
		{ value: 'forge', label: 'Forge' },
		{ value: 'neoforge', label: 'NeoForge' },
		{ value: 'quilt', label: 'Quilt' }
	];

	const SORT_OPTIONS = [
		{ value: String(ModSearchSort.RELEVANCE), label: 'Relevance' },
		{ value: String(ModSearchSort.DOWNLOADS), label: 'Downloads' },
		{ value: String(ModSearchSort.FOLLOWS), label: 'Follows' },
		{ value: String(ModSearchSort.UPDATED), label: 'Recently Updated' },
		{ value: String(ModSearchSort.NEWEST), label: 'Newest' }
	];

	let step = $state<'browse' | 'review'>('browse');
	let selectedProvider = $state<ModProvider>(ModProvider.MODRINTH);
	let query = $state('');
	let sort = $state<ModSearchSort>(ModSearchSort.RELEVANCE);
	let gameVersion = $state('');
	let modLoader = $state('');
	let serverSideOnly = $state(true);
	let page = $state(1);
	const pageSize = 20;

	let mcVersions = $state<string[]>([]);
	let searchLoading = $state(false);
	let loadingMore = $state(false);
	let reachedEnd = $state(false);
	let searchError = $state('');
	let searchResults = $state<CatalogMod[]>([]);
	let totalResults = $state(0);
	let resultsScrollEl = $state<HTMLDivElement | null>(null);
	let loadMoreSentinel = $state<HTMLDivElement | null>(null);

	let activeMod = $state<CatalogMod | null>(null);
	let activeDetails = $state<CatalogMod | null>(null);
	let activeVersions = $state<CatalogModVersion[]>([]);
	let detailLoading = $state(false);
	let versionsLoading = $state(false);
	let includeAllVersions = $state(false);
	let selectedVersionId = $state('');

	let cart = new SvelteMap<string, CartItem>();

	// Review & Install state
	let resolvingPlan = $state(false);
	let planError = $state('');
	let planWarnings = $state<string[]>([]);
	let planItems = $state<ResolvedModInstall[]>([]);
	let reviewChecked = new SvelteMap<string, boolean>();
	let reviewOverrides = new SvelteMap<string, VersionOverride>();
	let reviewVersionChoices = new SvelteMap<string, CatalogModVersion[]>();
	let reviewLoadingVersions = new SvelteMap<string, boolean>();
	let installStatuses = new SvelteMap<string, InstallRowStatus>();
	let installing = $state(false);
	let cancelRequested = $state(false);
	let installDoneCount = $state(0);
	let installTotalCount = $state(0);
	let currentInstallName = $state('');

	let searchSeq = 0;
	let detailSeq = 0;
	let wasOpen = false;

	function itemKey(provider: ModProvider, projectId: string): string {
		return `${provider}:${projectId}`;
	}

	let cfAvailable = $derived(catalogContext?.providersAvailable?.['curseforge'] ?? false);
	let cfBlocked = $derived(selectedProvider === ModProvider.CURSEFORGE && !cfAvailable);

	let allGameVersions = $derived.by(() => {
		const def = catalogContext?.mcVersion || server.mcVersion || '';
		if (!def || mcVersions.includes(def)) return mcVersions;
		return [def, ...mcVersions];
	});

	let loaderChoices = $derived.by(() => {
		const extra = (catalogContext?.loaders ?? []).filter(
			(l) => !LOADER_OPTIONS.some((o) => o.value === l)
		);
		return [
			...LOADER_OPTIONS,
			...extra.map((l) => ({ value: l, label: l.charAt(0).toUpperCase() + l.slice(1) }))
		];
	});

	let activeCartEntry = $derived(
		activeMod ? cart.get(itemKey(activeMod.provider, activeMod.projectId)) : undefined
	);

	let activeSelectedVersion = $derived(
		activeVersions.find((v) => v.versionId === selectedVersionId) ?? null
	);

	let selectedDeps = $derived(activeSelectedVersion?.dependencies ?? []);
	let requiredDeps = $derived(selectedDeps.filter((d) => d.required));
	let optionalDeps = $derived(selectedDeps.filter((d) => !d.required));

	let checkedPlanItems = $derived(
		planItems.filter((item) => reviewChecked.get(itemKey(item.provider, item.projectId)) ?? true)
	);

	let failedPlanCount = $derived(
		checkedPlanItems.filter(
			(item) => installStatuses.get(itemKey(item.provider, item.projectId))?.state === 'error'
		).length
	);

	$effect(() => {
		if (open && !wasOpen) {
			wasOpen = true;
			untrack(() => initDialog());
		} else if (!open && wasOpen) {
			wasOpen = false;
			debouncedSearch.cancel();
		}
	});

	$effect(() => {
		if (!open || step !== 'browse' || cfBlocked || !resultsScrollEl || !loadMoreSentinel) return;
		const observer = new IntersectionObserver(
			(entries) => {
				if (entries.some((e) => e.isIntersecting)) {
					void loadNextPage();
				}
			},
			{ root: resultsScrollEl, rootMargin: '200px' }
		);
		observer.observe(loadMoreSentinel);
		return () => observer.disconnect();
	});

	async function initDialog() {
		step = 'browse';
		selectedProvider = ModProvider.MODRINTH;
		query = '';
		sort = ModSearchSort.RELEVANCE;
		gameVersion = catalogContext?.mcVersion || server.mcVersion || '';
		modLoader = catalogContext?.loaders?.[0] ?? '';
		serverSideOnly = true;
		page = 1;
		cart.clear();
		activeMod = null;
		activeDetails = null;
		activeVersions = [];
		selectedVersionId = '';
		includeAllVersions = false;
		resetReviewState();

		void loadMcVersions();
		await searchMods(true);
	}

	function resetReviewState() {
		resolvingPlan = false;
		planError = '';
		planWarnings = [];
		planItems = [];
		reviewChecked.clear();
		reviewOverrides.clear();
		reviewVersionChoices.clear();
		reviewLoadingVersions.clear();
		installStatuses.clear();
		installing = false;
		cancelRequested = false;
		installDoneCount = 0;
		installTotalCount = 0;
		currentInstallName = '';
	}

	async function loadMcVersions() {
		if (mcVersions.length > 0) return;
		try {
			const res = await rpcClient.minecraft.getMinecraftVersions({}, silentCallOptions);
			mcVersions = res.versions.filter((v) => v.type === 'release').map((v) => v.id);
		} catch {
			// Fallback gracefully to server.mcVersion only
		}
	}

	function hasReachedCatalogEnd(loadedCount: number, total: number, currentPage: number, batchLen: number): boolean {
		if (batchLen === 0) return true;
		if (total > 0 && loadedCount >= total) return true;
		if (selectedProvider === ModProvider.CURSEFORGE && currentPage * pageSize >= 10000) return true;
		return false;
	}

	async function searchMods(resetPage = true) {
		if (resetPage) {
			page = 1;
			reachedEnd = false;
			loadingMore = false;
			if (resultsScrollEl) resultsScrollEl.scrollTop = 0;
		}
		if (cfBlocked) {
			searchResults = [];
			totalResults = 0;
			reachedEnd = true;
			searchError = '';
			return;
		}
		const seq = ++searchSeq;
		searchLoading = true;
		searchError = '';
		try {
			const res = await rpcClient.mod.searchCatalogMods(
				{
					serverId: server.id,
					provider: selectedProvider,
					query: query.trim(),
					gameVersion,
					modLoader,
					sort,
					serverSideOnly,
					page,
					pageSize,
					projectType: catalogContext?.projectType || 'mod'
				},
				silentCallOptions
			);
			if (seq !== searchSeq) return;
			searchResults = res.mods;
			totalResults = res.total;
			reachedEnd = hasReachedCatalogEnd(res.mods.length, res.total, page, res.mods.length);
			// Keep right-pane detail synced if current activeMod appears in results, else auto-select first
			if (
				!activeMod ||
				activeMod.provider !== selectedProvider ||
				!res.mods.some((m) => m.projectId === activeMod?.projectId)
			) {
				if (res.mods.length > 0) {
					void selectProject(res.mods[0]);
				} else {
					activeMod = null;
					activeDetails = null;
					activeVersions = [];
				}
			}
		} catch (err) {
			if (seq !== searchSeq) return;
			searchError = rpcErrorMessage(err, 'Failed to search mods');
			searchResults = [];
			totalResults = 0;
			reachedEnd = true;
		} finally {
			if (seq === searchSeq) searchLoading = false;
		}
	}

	async function loadNextPage() {
		if (searchLoading || loadingMore || reachedEnd || cfBlocked || searchResults.length === 0) return;
		const seq = searchSeq;
		const nextPage = page + 1;
		loadingMore = true;
		try {
			const res = await rpcClient.mod.searchCatalogMods(
				{
					serverId: server.id,
					provider: selectedProvider,
					query: query.trim(),
					gameVersion,
					modLoader,
					sort,
					serverSideOnly,
					page: nextPage,
					pageSize,
					projectType: catalogContext?.projectType || 'mod'
				},
				silentCallOptions
			);
			if (seq !== searchSeq) return;
			page = nextPage;
			const existingKeys = new SvelteSet(searchResults.map((m) => itemKey(m.provider, m.projectId)));
			const appended = res.mods.filter((m) => !existingKeys.has(itemKey(m.provider, m.projectId)));
			searchResults = [...searchResults, ...appended];
			totalResults = res.total;
			reachedEnd = hasReachedCatalogEnd(searchResults.length, res.total, nextPage, res.mods.length);
		} catch {
			// Leave list intact; user can retry scrolling or clicking Load more
		} finally {
			if (seq === searchSeq) loadingMore = false;
		}
	}

	const debouncedSearch = debounce(() => {
		void searchMods(true);
	}, 350);

	function switchProvider(provider: ModProvider) {
		if (selectedProvider === provider) return;
		debouncedSearch.cancel();
		selectedProvider = provider;
		activeMod = null;
		activeDetails = null;
		activeVersions = [];
		selectedVersionId = '';
		void searchMods(true);
	}

	async function selectProject(mod: CatalogMod) {
		const seq = ++detailSeq;
		activeMod = mod;
		activeDetails = mod;
		activeVersions = [];
		selectedVersionId = '';
		includeAllVersions = false;
		detailLoading = true;
		versionsLoading = true;

		try {
			const [detailsRes, versionsRes] = await Promise.all([
				rpcClient.mod.getCatalogMod(
					{ serverId: server.id, provider: mod.provider, projectId: mod.projectId },
					silentCallOptions
				),
				rpcClient.mod.getCatalogModVersions(
					{
						serverId: server.id,
						provider: mod.provider,
						projectId: mod.projectId,
						gameVersion,
						modLoader,
						includeAllVersions: false
					},
					silentCallOptions
				)
			]);
			if (seq !== detailSeq) return;
			if (detailsRes.mod) activeDetails = detailsRes.mod;
			activeVersions = versionsRes.versions;
			pickDefaultVersion(mod);
		} catch {
			if (seq !== detailSeq) return;
		} finally {
			if (seq === detailSeq) {
				detailLoading = false;
				versionsLoading = false;
			}
		}
	}

	async function reloadActiveVersions() {
		if (!activeMod) return;
		const mod = activeMod;
		const seq = ++detailSeq;
		versionsLoading = true;
		try {
			const res = await rpcClient.mod.getCatalogModVersions(
				{
					serverId: server.id,
					provider: mod.provider,
					projectId: mod.projectId,
					gameVersion,
					modLoader,
					includeAllVersions
				},
				silentCallOptions
			);
			if (seq !== detailSeq) return;
			activeVersions = res.versions;
			if (!activeVersions.some((v) => v.versionId === selectedVersionId)) {
				pickDefaultVersion(mod);
			}
		} catch {
			if (seq !== detailSeq) return;
		} finally {
			if (seq === detailSeq) versionsLoading = false;
		}
	}

	function pickDefaultVersion(mod: CatalogMod) {
		const existing = cart.get(itemKey(mod.provider, mod.projectId));
		if (existing && activeVersions.some((v) => v.versionId === existing.versionId)) {
			selectedVersionId = existing.versionId;
			return;
		}
		const rel = activeVersions.find((v) => v.releaseType === ReleaseType.RELEASE);
		selectedVersionId = rel?.versionId ?? activeVersions[0]?.versionId ?? '';
	}

	function addOrUpdateActiveCart() {
		if (!activeMod || !selectedVersionId) return;
		const key = itemKey(activeMod.provider, activeMod.projectId);
		const ver = activeVersions.find((v) => v.versionId === selectedVersionId);
		cart.set(key, {
			key,
			provider: activeMod.provider,
			projectId: activeMod.projectId,
			name: activeDetails?.name || activeMod.name,
			versionId: selectedVersionId,
			versionNumber: ver?.versionNumber || ver?.name || selectedVersionId
		});
	}

	function removeActiveFromCart() {
		if (!activeMod) return;
		cart.delete(itemKey(activeMod.provider, activeMod.projectId));
	}

	async function enterReviewStep() {
		if (cart.size === 0) return;
		step = 'review';
		resetReviewState();
		resolvingPlan = true;
		try {
			const res = await rpcClient.mod.resolveModInstallPlan(
				{
					serverId: server.id,
					selections: Array.from(cart.values()).map((c) =>
						create(ModSelectionSchema, {
							provider: c.provider,
							projectId: c.projectId,
							versionId: c.versionId
						})
					),
					gameVersion,
					modLoader
				},
				silentCallOptions
			);
			planItems = res.items;
			planWarnings = res.warnings;
			for (const item of res.items) {
				const k = itemKey(item.provider, item.projectId);
				reviewChecked.set(k, true);
				installStatuses.set(k, { state: 'pending' });
			}
		} catch (err) {
			planError = rpcErrorMessage(err, 'Failed to resolve mod dependencies');
		} finally {
			resolvingPlan = false;
		}
	}

	async function loadReviewRowVersions(item: ResolvedModInstall) {
		const k = itemKey(item.provider, item.projectId);
		if (reviewVersionChoices.has(k) || reviewLoadingVersions.get(k)) return;
		reviewLoadingVersions.set(k, true);
		try {
			const res = await rpcClient.mod.getCatalogModVersions(
				{
					serverId: server.id,
					provider: item.provider,
					projectId: item.projectId,
					gameVersion,
					modLoader,
					includeAllVersions: false
				},
				silentCallOptions
			);
			reviewVersionChoices.set(k, res.versions);
		} catch {
			// Ignore; fallback keeps current version
		} finally {
			reviewLoadingVersions.set(k, false);
		}
	}

	function effectiveItemVersion(item: ResolvedModInstall): VersionOverride {
		const override = reviewOverrides.get(itemKey(item.provider, item.projectId));
		if (override) return override;
		return {
			versionId: item.versionId,
			versionNumber: item.versionNumber || item.versionName,
			fileName: item.fileName,
			fileSize: item.fileSize,
			releaseType: item.releaseType
		};
	}

	function setReviewItemVersion(item: ResolvedModInstall, ver: CatalogModVersion) {
		reviewOverrides.set(itemKey(item.provider, item.projectId), {
			versionId: ver.versionId,
			versionNumber: ver.versionNumber || ver.name,
			fileName: ver.fileName,
			fileSize: ver.fileSize,
			releaseType: ver.releaseType
		});
	}

	function removeReviewItem(item: ResolvedModInstall) {
		const k = itemKey(item.provider, item.projectId);
		planItems = planItems.filter((i) => itemKey(i.provider, i.projectId) !== k);
		reviewChecked.delete(k);
		reviewOverrides.delete(k);
		installStatuses.delete(k);
		if (!item.isDependency) {
			cart.delete(k);
		}
	}

	async function runInstall() {
		const queue = checkedPlanItems.filter((item) => {
			const st = installStatuses.get(itemKey(item.provider, item.projectId));
			return !st || st.state !== 'done';
		});
		if (queue.length === 0) return;

		installing = true;
		cancelRequested = false;
		installDoneCount = 0;
		installTotalCount = queue.length;

		let installedAny = false;
		let errorCount = 0;

		for (const item of queue) {
			if (cancelRequested) break;
			const k = itemKey(item.provider, item.projectId);
			const chosen = effectiveItemVersion(item);
			currentInstallName = item.name;
			installStatuses.set(k, { state: 'installing' });

			try {
				await rpcClient.mod.installCatalogMod(
					{
						serverId: server.id,
						provider: item.provider,
						projectId: item.projectId,
						versionId: chosen.versionId,
						replaceModId: item.replacesModId
					},
					silentCallOptions
				);
				installStatuses.set(k, { state: 'done' });
				installedAny = true;
			} catch (err) {
				installStatuses.set(k, {
					state: 'error',
					error: rpcErrorMessage(err, 'Install failed')
				});
				errorCount++;
			}
			installDoneCount++;
		}

		installing = false;
		currentInstallName = '';

		if (installedAny) {
			await onInstalled();
		}

		if (errorCount === 0 && !cancelRequested) {
			notify.success(
				`Installed ${queue.length} ${queue.length === 1 ? 'mod' : 'mods'}`,
				{ description: restartHint(server) }
			);
			open = false;
		} else if (errorCount > 0) {
			notify.error(`${errorCount} ${errorCount === 1 ? 'mod' : 'mods'} failed to install`);
		} else if (cancelRequested) {
			notify.info('Remaining mod installations cancelled');
		}
	}

	function handleOpenChange(next: boolean) {
		if (!next && installing) return;
		open = next;
	}
</script>

<Dialog {open} onOpenChange={handleOpenChange}>
	<DialogContent
		showCloseButton={false}
		class="flex h-[88vh] max-h-[840px] w-full max-w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-5xl"
	>
		<!-- Dialog Header -->
		<header class="flex shrink-0 items-center justify-between gap-3 border-b bg-muted/30 px-4 py-3 sm:px-5">
			<div class="flex min-w-0 items-center gap-3">
				{#if step === 'review'}
					<Button
						size="icon"
						variant="ghost"
						class="size-8 shrink-0"
						disabled={installing}
						onclick={() => (step = 'browse')}
						title="Back to catalog"
					>
						<ArrowLeft class="size-4" />
					</Button>
				{/if}
				<div class="min-w-0">
					<h2 class="truncate text-base font-semibold">
						{step === 'browse' ? 'Add Mods' : 'Review & Confirm Installation'}
					</h2>
					<p class="truncate text-xs text-muted-foreground">
						{step === 'browse'
							? 'Browse Modrinth and CurseForge, select mods, then review dependencies before installing.'
							: 'Verify selected mods and automatically resolved required dependencies.'}
					</p>
				</div>
			</div>

			<div class="flex shrink-0 items-center gap-2">
				{#if step === 'browse'}
					<div class="inline-flex rounded-lg border bg-background p-0.5">
						<button
							type="button"
							class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors {selectedProvider ===
							ModProvider.MODRINTH
								? 'bg-primary text-primary-foreground'
								: 'text-muted-foreground hover:text-foreground'}"
							onclick={() => switchProvider(ModProvider.MODRINTH)}
						>
							Modrinth
						</button>
						<button
							type="button"
							class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors {selectedProvider ===
							ModProvider.CURSEFORGE
								? 'bg-primary text-primary-foreground'
								: 'text-muted-foreground hover:text-foreground'}"
							onclick={() => switchProvider(ModProvider.CURSEFORGE)}
						>
							CurseForge
						</button>
					</div>
				{/if}
				<Button
					size="icon"
					variant="ghost"
					class="size-8"
					disabled={installing}
					onclick={() => (open = false)}
					title="Close"
				>
					<X class="size-4" />
				</Button>
			</div>
		</header>

		{#if step === 'browse'}
			<!-- Filter Toolbar -->
			<div class="flex shrink-0 flex-wrap items-center gap-2 border-b px-4 py-2.5 sm:px-5">
				<div class="relative min-w-[200px] flex-1">
					<Search class="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
					<Input
						type="search"
						placeholder="Search {providerLabel(selectedProvider)} mods..."
						class="h-8 pl-8 text-sm"
						bind:value={query}
						oninput={() => debouncedSearch()}
						onkeydown={(e) => {
							if (e.key === 'Enter') {
								debouncedSearch.cancel();
								void searchMods(true);
							}
						}}
					/>
				</div>

				<Select
					type="single"
					value={String(sort)}
					onValueChange={(v: string | undefined) => {
						sort = Number(v || ModSearchSort.RELEVANCE) as ModSearchSort;
						void searchMods(true);
					}}
				>
					<SelectTrigger class="h-8 w-36 text-xs">
						<span class="truncate">
							{SORT_OPTIONS.find((o) => o.value === String(sort))?.label ?? 'Relevance'}
						</span>
					</SelectTrigger>
					<SelectContent>
						{#each SORT_OPTIONS as opt (opt.value)}
							<SelectItem value={opt.value}>{opt.label}</SelectItem>
						{/each}
					</SelectContent>
				</Select>

				<Select
					type="single"
					value={gameVersion}
					onValueChange={(v: string | undefined) => {
						gameVersion = v || '';
						void searchMods(true);
						if (activeMod && !includeAllVersions) void reloadActiveVersions();
					}}
				>
					<SelectTrigger class="h-8 w-32 text-xs">
						<span class="truncate">{gameVersion || 'Any version'}</span>
					</SelectTrigger>
					<SelectContent>
						<SelectItem value="">Any version</SelectItem>
						{#each allGameVersions as v (v)}
							<SelectItem value={v}>{v}</SelectItem>
						{/each}
					</SelectContent>
				</Select>

				<Select
					type="single"
					value={modLoader}
					onValueChange={(v: string | undefined) => {
						modLoader = v || '';
						void searchMods(true);
						if (activeMod && !includeAllVersions) void reloadActiveVersions();
					}}
				>
					<SelectTrigger class="h-8 w-32 text-xs">
						<span class="truncate">
							{loaderChoices.find((l) => l.value === modLoader)?.label ?? 'Any loader'}
						</span>
					</SelectTrigger>
					<SelectContent>
						{#each loaderChoices as l (l.value)}
							<SelectItem value={l.value}>{l.label}</SelectItem>
						{/each}
					</SelectContent>
				</Select>

				<label class="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none">
					<Checkbox
						checked={serverSideOnly}
						onCheckedChange={(checked) => {
							serverSideOnly = Boolean(checked);
							void searchMods(true);
						}}
					/>
					<span>Server-compatible only</span>
				</label>
			</div>

			{#if cfBlocked}
				<div class="p-4 sm:p-5">
					<Alert>
						<AlertCircle class="size-4" />
						<AlertTitle>CurseForge API key required</AlertTitle>
						<AlertDescription class="space-y-2">
							<p>
								To browse CurseForge mods while the DiscoPanel index is disabled, configure a
								CurseForge API key in Settings.
							</p>
							<Button size="sm" variant="outline" href="{resolve('/settings')}#cfApiKey">
								<Settings class="size-3.5" />
								Configure in Settings
							</Button>
						</AlertDescription>
					</Alert>
				</div>
			{:else}
				<!-- Split Pane Body -->
				<div class="grid min-h-0 flex-1 grid-cols-1 md:grid-cols-[minmax(0,1.08fr)_minmax(0,0.92fr)]">
					<!-- Left: Infinite-Scroll Search Results -->
					<div class="flex min-h-0 flex-col border-b md:border-r md:border-b-0">
						<div bind:this={resultsScrollEl} class="min-h-0 flex-1 overflow-y-auto">
							{#if searchLoading}
								<div class="space-y-2 p-3">
									{#each Array(6) as _, i (i)}
										<Skeleton class="h-16 rounded-lg" />
									{/each}
								</div>
							{:else if searchError}
								<div class="p-4">
									<Alert variant="destructive">
										<AlertCircle class="size-4" />
										<AlertTitle>Search failed</AlertTitle>
										<AlertDescription>{searchError}</AlertDescription>
									</Alert>
								</div>
							{:else if searchResults.length === 0}
								<div class="flex h-full items-center justify-center p-4">
									<EmptyState
										icon={Package}
										title="No mods found"
										description="Try adjusting your search query, Minecraft version, or loader filter."
									/>
								</div>
							{:else}
								<div class="divide-y">
									{#each searchResults as mod (`${mod.provider}:${mod.projectId}`)}
										{@const isActive =
											activeMod?.provider === mod.provider && activeMod?.projectId === mod.projectId}
										{@const inCart = cart.has(itemKey(mod.provider, mod.projectId))}
										<button
											type="button"
											onclick={() => selectProject(mod)}
											class="flex w-full items-start gap-3 px-4 py-2.5 text-left transition-colors hover:bg-accent/40 {isActive
												? 'bg-accent/60'
												: ''}"
										>
											{#if mod.iconUrl}
												<img
													src={mod.iconUrl}
													alt={mod.name}
													loading="lazy"
													class="size-10 shrink-0 rounded-md border object-cover"
												/>
											{:else}
												<div
													class="flex size-10 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground"
												>
													<Package class="size-4" />
												</div>
											{/if}

											<div class="min-w-0 flex-1">
												<div class="flex flex-wrap items-center gap-1.5">
													<span class="truncate text-sm font-medium">{mod.name}</span>
													{#if mod.installed}
														<Badge variant="secondary" class="text-[10px]">Installed</Badge>
													{/if}
													{#if mod.isClientOnly}
														<Badge variant="outline" class="text-[10px] {TONE_BADGE.warn}">
															Client-only
														</Badge>
													{/if}
													{#if inCart}
														<Badge variant="outline" class="text-[10px] {TONE_BADGE.ok}">
															<Check class="size-2.5" />
															Selected
														</Badge>
													{/if}
												</div>
												<p class="mt-0.5 line-clamp-1 text-xs text-muted-foreground">
													{mod.summary}
												</p>
												<div class="mt-1 flex items-center gap-3 text-[11px] text-muted-foreground">
													{#if mod.author}
														<span class="truncate">by {mod.author}</span>
													{/if}
													<span class="tabular inline-flex shrink-0 items-center gap-1">
														<Download class="size-3" />
														{formatCompactCount(mod.downloads)}
													</span>
												</div>
											</div>
										</button>
									{/each}
								</div>

								<div
									bind:this={loadMoreSentinel}
									class="flex items-center justify-center border-t px-4 py-3 text-xs text-muted-foreground"
								>
									{#if loadingMore}
										<Loader2 class="mr-2 size-3.5 animate-spin" />
										Loading more mods...
									{:else if reachedEnd}
										Showing all {searchResults.length}
										{totalResults > searchResults.length ? `of ${totalResults}` : ''} mods
									{:else}
										<Button
											size="sm"
											variant="ghost"
											class="h-7 px-2.5 text-xs"
											onclick={() => void loadNextPage()}
										>
											Load more mods
										</Button>
									{/if}
								</div>
							{/if}
						</div>
					</div>

					<!-- Right: Mod Detail & Version Selection -->
					<div class="flex min-h-0 flex-col bg-muted/10">
						{#if !activeMod}
							<div class="flex h-full items-center justify-center p-6 text-center text-sm text-muted-foreground">
								Select a mod on the left to inspect details and choose a version.
							</div>
						{:else}
							{@const detail = activeDetails ?? activeMod}
							<div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 sm:p-5">
								<div class="flex items-start gap-3">
									{#if detail.iconUrl}
										<img
											src={detail.iconUrl}
											alt={detail.name}
											class="size-12 shrink-0 rounded-lg border object-cover"
										/>
									{:else}
										<div
											class="flex size-12 shrink-0 items-center justify-center rounded-lg border bg-muted/40 text-muted-foreground"
										>
											<Package class="size-5" />
										</div>
									{/if}
									<div class="min-w-0 flex-1">
										<h3 class="text-base font-semibold leading-snug">{detail.name}</h3>
										<div class="mt-1 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
											<Badge variant="secondary">{providerLabel(detail.provider)}</Badge>
											{#if detail.author}
												<span>by {detail.author}</span>
											{/if}
											<span class="tabular inline-flex items-center gap-1">
												<Download class="size-3" />
												{formatCompactCount(detail.downloads)}
											</span>
										</div>
									</div>
								</div>

								{#if detail.isClientOnly}
									<Alert class="border-status-warn/30 bg-status-warn/10 text-status-warn">
										<AlertTriangle class="size-4" />
										<AlertTitle>Client-only mod</AlertTitle>
										<AlertDescription class="text-xs">
											This mod is marked as client-side only and may fail to load or crash a dedicated
											server.
										</AlertDescription>
									</Alert>
								{/if}

								{#if detail.installed}
									<Alert>
										<Info class="size-4" />
										<AlertDescription class="text-xs">
											Already installed on this server
											{detail.installedVersionNumber ? `(${detail.installedVersionNumber})` : ''}.
											Installing another version will replace it.
										</AlertDescription>
									</Alert>
								{/if}

								{#if detail.summary}
									<p class="text-sm leading-relaxed text-muted-foreground">{detail.summary}</p>
								{/if}

								<!-- External Links -->
								{#if detail.websiteUrl || detail.sourceUrl || detail.issuesUrl || detail.wikiUrl}
									<div class="flex flex-wrap gap-1.5">
										{#if detail.websiteUrl}
											<Button
												size="sm"
												variant="outline"
												class="h-7 px-2.5 text-xs"
												href={detail.websiteUrl}
												target="_blank"
												rel="noopener noreferrer"
											>
												<ExternalLink class="size-3" />
												{providerLabel(detail.provider)}
											</Button>
										{/if}
										{#if detail.sourceUrl}
											<Button
												size="sm"
												variant="outline"
												class="h-7 px-2.5 text-xs"
												href={detail.sourceUrl}
												target="_blank"
												rel="noopener noreferrer"
											>
												Source
											</Button>
										{/if}
										{#if detail.issuesUrl}
											<Button
												size="sm"
												variant="outline"
												class="h-7 px-2.5 text-xs"
												href={detail.issuesUrl}
												target="_blank"
												rel="noopener noreferrer"
											>
												Issues
											</Button>
										{/if}
										{#if detail.wikiUrl}
											<Button
												size="sm"
												variant="outline"
												class="h-7 px-2.5 text-xs"
												href={detail.wikiUrl}
												target="_blank"
												rel="noopener noreferrer"
											>
												Wiki
											</Button>
										{/if}
									</div>
								{/if}

								{#if detail.loaders.length > 0}
									<div class="flex flex-wrap gap-1">
										{#each detail.loaders as l (l)}
											<Badge variant="outline" class="text-[11px] capitalize">{l}</Badge>
										{/each}
									</div>
								{/if}

								<!-- Version Selector -->
								<div class="space-y-2 rounded-lg border bg-card p-3">
									<div class="flex items-center justify-between gap-2">
										<span class="text-xs font-medium">Version</span>
										<label class="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none">
											<Checkbox
												checked={includeAllVersions}
												onCheckedChange={(checked) => {
													includeAllVersions = Boolean(checked);
													void reloadActiveVersions();
												}}
											/>
											<span>Show all versions</span>
										</label>
									</div>

									{#if versionsLoading}
										<div class="flex items-center gap-2 py-2 text-xs text-muted-foreground">
											<Loader2 class="size-3.5 animate-spin" />
											Loading versions...
										</div>
									{:else if activeVersions.length === 0}
										<p class="text-xs text-muted-foreground">
											No versions match the selected Minecraft version and loader. Enable "Show all
											versions" to inspect everything.
										</p>
									{:else}
										<Select
											type="single"
											value={selectedVersionId}
											onValueChange={(v: string | undefined) => {
												selectedVersionId = v || '';
											}}
										>
											<SelectTrigger class="h-8 w-full text-xs">
												<span class="truncate">
													{#if activeSelectedVersion}
														{activeSelectedVersion.versionNumber || activeSelectedVersion.name}
														({releaseLabel(activeSelectedVersion.releaseType)})
													{:else}
														Select version
													{/if}
												</span>
											</SelectTrigger>
											<SelectContent>
												{#each activeVersions as ver (ver.versionId)}
													<SelectItem value={ver.versionId}>
														<div class="flex items-center gap-2">
															<span class="truncate">{ver.versionNumber || ver.name}</span>
															<span class="text-[10px] text-muted-foreground">
																{releaseLabel(ver.releaseType)} · {formatDate(ver.fileDate)}
															</span>
														</div>
													</SelectItem>
												{/each}
											</SelectContent>
										</Select>

										{#if activeSelectedVersion}
											<div class="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
												<Badge
													variant="outline"
													class="text-[10px] {releaseToneClass(activeSelectedVersion.releaseType)}"
												>
													{releaseLabel(activeSelectedVersion.releaseType)}
												</Badge>
												<span class="font-mono">{activeSelectedVersion.fileName}</span>
												<span class="tabular">{formatBytes(Number(activeSelectedVersion.fileSize))}</span>
												{#if activeSelectedVersion.fileDate}
													<span>{formatDate(activeSelectedVersion.fileDate)}</span>
												{/if}
											</div>

											{#if activeSelectedVersion.changelog}
												<details class="pt-1 text-xs">
													<summary class="cursor-pointer font-medium text-muted-foreground hover:text-foreground">
														Changelog
													</summary>
													<pre
														class="mt-1.5 max-h-36 overflow-y-auto rounded bg-muted/50 p-2 font-sans text-xs whitespace-pre-wrap text-muted-foreground"
													>{activeSelectedVersion.changelog}</pre>
												</details>
											{/if}
										{/if}
									{/if}
								</div>

								{#if activeSelectedVersion}
									<!-- Dependencies Info -->
									<div class="space-y-2 rounded-lg border bg-card p-3">
										<div class="flex items-center justify-between gap-2">
											<span class="text-xs font-medium">Dependencies</span>
											{#if selectedDeps.length > 0}
												<span class="text-[11px] text-muted-foreground">
													{requiredDeps.length} required{optionalDeps.length > 0
														? ` · ${optionalDeps.length} optional`
														: ''}
												</span>
											{/if}
										</div>

										{#if selectedDeps.length === 0}
											<p class="text-xs text-muted-foreground">
												No dependencies required for this version.
											</p>
										{:else}
											<div class="space-y-1.5">
												{#each requiredDeps as dep (`req:${dep.projectId}:${dep.versionId}`)}
													<div class="flex items-center gap-2 rounded-md border bg-muted/20 px-2.5 py-1.5">
														{#if dep.iconUrl}
															<img
																src={dep.iconUrl}
																alt={dep.name || dep.projectId}
																class="size-6 shrink-0 rounded border object-cover"
															/>
														{:else}
															<div
																class="flex size-6 shrink-0 items-center justify-center rounded border bg-muted/40 text-muted-foreground"
															>
																<Package class="size-3" />
															</div>
														{/if}
														<div class="min-w-0 flex-1">
															<div class="flex flex-wrap items-center gap-1.5">
																<span class="truncate text-xs font-medium">
																	{dep.name || dep.projectId}
																</span>
																<Badge variant="outline" class="px-1.5 py-0 text-[10px]">
																	Required
																</Badge>
																{#if dep.installed}
																	<Badge variant="outline" class="px-1.5 py-0 text-[10px] {TONE_BADGE.ok}">
																		Installed
																	</Badge>
																{/if}
															</div>
															{#if !dep.installed}
																<p class="text-[10px] text-muted-foreground">
																	Auto-added in Review & Confirm
																</p>
															{/if}
														</div>
														{#if dep.websiteUrl}
															<Button
																size="icon"
																variant="ghost"
																class="size-7 shrink-0 text-muted-foreground hover:text-foreground"
																href={dep.websiteUrl}
																target="_blank"
																rel="noopener noreferrer"
																title="Open dependency page"
															>
																<ExternalLink class="size-3.5" />
															</Button>
														{/if}
													</div>
												{/each}

												{#each optionalDeps as dep (`opt:${dep.projectId}:${dep.versionId}`)}
													<div class="flex items-center gap-2 rounded-md border bg-muted/10 px-2.5 py-1.5">
														{#if dep.iconUrl}
															<img
																src={dep.iconUrl}
																alt={dep.name || dep.projectId}
																class="size-6 shrink-0 rounded border object-cover"
															/>
														{:else}
															<div
																class="flex size-6 shrink-0 items-center justify-center rounded border bg-muted/40 text-muted-foreground"
															>
																<Package class="size-3" />
															</div>
														{/if}
														<div class="min-w-0 flex-1">
															<div class="flex flex-wrap items-center gap-1.5">
																<span class="truncate text-xs font-medium">
																	{dep.name || dep.projectId}
																</span>
																<Badge variant="secondary" class="px-1.5 py-0 text-[10px]">
																	Optional
																</Badge>
																{#if dep.installed}
																	<Badge variant="outline" class="px-1.5 py-0 text-[10px] {TONE_BADGE.ok}">
																		Installed
																	</Badge>
																{/if}
															</div>
														</div>
														{#if dep.websiteUrl}
															<Button
																size="icon"
																variant="ghost"
																class="size-7 shrink-0 text-muted-foreground hover:text-foreground"
																href={dep.websiteUrl}
																target="_blank"
																rel="noopener noreferrer"
																title="Open dependency page"
															>
																<ExternalLink class="size-3.5" />
															</Button>
														{/if}
													</div>
												{/each}
											</div>
										{/if}
									</div>
								{/if}
							</div>

							<!-- Add/Remove Selection CTA -->
							<div class="flex shrink-0 items-center gap-2 border-t bg-card px-4 py-3">
								{#if activeCartEntry}
									{#if selectedVersionId && activeCartEntry.versionId !== selectedVersionId}
										<Button size="sm" class="flex-1" onclick={addOrUpdateActiveCart}>
											<Check class="size-3.5" />
											Update selected version
										</Button>
										<Button size="sm" variant="outline" onclick={removeActiveFromCart}>
											Remove
										</Button>
									{:else}
										<Button
											size="sm"
											variant="outline"
											class="flex-1"
											onclick={removeActiveFromCart}
										>
											<Check class="size-3.5 text-status-ok" />
											Selected — Click to remove
										</Button>
									{/if}
								{:else}
									<Button
										size="sm"
										class="flex-1"
										disabled={!selectedVersionId || detailLoading || versionsLoading}
										onclick={addOrUpdateActiveCart}
									>
										<Plus class="size-3.5" />
										Select mod for download
									</Button>
								{/if}
							</div>
						{/if}
					</div>
				</div>
			{/if}
		{:else}
			<!-- Review & Confirm Step -->
			<div class="flex min-h-0 flex-1 flex-col overflow-hidden">
				{#if resolvingPlan}
					<div class="flex flex-1 flex-col items-center justify-center gap-2 p-8 text-sm text-muted-foreground">
						<Loader2 class="size-6 animate-spin" />
						Resolving dependencies...
					</div>
				{:else if planError}
					<div class="p-5">
						<Alert variant="destructive">
							<AlertCircle class="size-4" />
							<AlertTitle>Could not prepare install plan</AlertTitle>
							<AlertDescription>{planError}</AlertDescription>
						</Alert>
					</div>
				{:else}
					{#if installing || installDoneCount > 0}
						<div class="shrink-0 border-b bg-muted/20 px-4 py-3 sm:px-5">
							<div class="mb-1.5 flex items-center justify-between text-xs">
								<span class="font-medium">
									{#if installing}
										Installing {installDoneCount + 1} of {installTotalCount}: {currentInstallName}
									{:else}
										Finished {installDoneCount} of {installTotalCount}
									{/if}
								</span>
								<span class="tabular text-muted-foreground">
									{installTotalCount > 0
										? Math.round((installDoneCount / installTotalCount) * 100)
										: 0}%
								</span>
							</div>
							<Progress
								value={installTotalCount > 0 ? (installDoneCount / installTotalCount) * 100 : 0}
								class="h-1.5"
							/>
						</div>
					{/if}

					{#if planWarnings.length > 0}
						<div class="shrink-0 border-b px-4 py-3 sm:px-5">
							<Alert class="border-status-warn/30 bg-status-warn/10 text-status-warn">
								<AlertTriangle class="size-4" />
								<AlertTitle>Review warnings</AlertTitle>
								<AlertDescription>
									<ul class="mt-1 list-disc space-y-0.5 pl-4 text-xs">
										{#each planWarnings as w (w)}
											<li>{w}</li>
										{/each}
									</ul>
								</AlertDescription>
							</Alert>
						</div>
					{/if}

					{#if planItems.length === 0}
						<div class="flex flex-1 items-center justify-center p-6">
							<EmptyState
								icon={Package}
								title="No mods queued"
								description="Go back to browse and select mods to install."
							/>
						</div>
					{:else}
						<div class="min-h-0 flex-1 divide-y overflow-y-auto">
							{#each planItems as item (`${item.provider}:${item.projectId}`)}
								{@const k = itemKey(item.provider, item.projectId)}
								{@const checked = reviewChecked.get(k) ?? true}
								{@const chosen = effectiveItemVersion(item)}
								{@const st = installStatuses.get(k)}
								{@const choices = reviewVersionChoices.get(k)}
								{@const loadingChoices = reviewLoadingVersions.get(k) ?? false}
								<div class="flex items-start gap-3 px-4 py-3 sm:px-5 {checked ? '' : 'opacity-55'}">
									<Checkbox
										class="mt-1"
										checked={checked}
										disabled={installing}
										onCheckedChange={(val) => reviewChecked.set(k, Boolean(val))}
									/>

									{#if item.iconUrl}
										<img
											src={item.iconUrl}
											alt={item.name}
											class="size-9 shrink-0 rounded-md border object-cover"
										/>
									{:else}
										<div
											class="flex size-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground"
										>
											<Package class="size-4" />
										</div>
									{/if}

									<div class="min-w-0 flex-1 space-y-1">
										<div class="flex flex-wrap items-center gap-1.5">
											<span class="text-sm font-medium">{item.name}</span>
											<Badge variant="secondary" class="text-[10px]">
												{providerLabel(item.provider)}
											</Badge>
											{#if item.isDependency}
												<Badge variant="outline" class="text-[10px]">
													Required by {item.requiredBy.join(', ')}
												</Badge>
											{:else}
												<Badge variant="outline" class="text-[10px]">Selected</Badge>
											{/if}
											{#if item.replacesFileName}
												<Badge variant="outline" class="text-[10px] {TONE_BADGE.busy}">
													Replaces {item.replacesVersion || item.replacesFileName}
												</Badge>
											{/if}
											{#if item.isClientOnly}
												<Badge variant="outline" class="text-[10px] {TONE_BADGE.warn}">
													Client-only
												</Badge>
											{/if}
										</div>

										<div class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
											<span class="font-mono">{chosen.fileName}</span>
											<span class="tabular">{formatBytes(Number(chosen.fileSize))}</span>
											{#if choices && choices.length > 0}
												<Select
													type="single"
													value={chosen.versionId}
													disabled={installing}
													onValueChange={(v: string | undefined) => {
														const picked = choices.find((c) => c.versionId === v);
														if (picked) setReviewItemVersion(item, picked);
													}}
												>
													<SelectTrigger class="h-6 w-auto min-w-[120px] px-2 text-[11px]">
														<span class="truncate">{chosen.versionNumber}</span>
													</SelectTrigger>
													<SelectContent>
														{#each choices as ch (ch.versionId)}
															<SelectItem value={ch.versionId}>
																{ch.versionNumber || ch.name} ({releaseLabel(ch.releaseType)})
															</SelectItem>
														{/each}
													</SelectContent>
												</Select>
											{:else}
												<Button
													size="sm"
													variant="ghost"
													class="h-6 px-2 text-[11px]"
													disabled={installing || loadingChoices}
													onclick={() => loadReviewRowVersions(item)}
												>
													{#if loadingChoices}
														<Loader2 class="size-3 animate-spin" />
													{/if}
													{chosen.versionNumber} · Change
												</Button>
											{/if}
										</div>

										{#if st?.state === 'error' && st.error}
											<p class="text-xs text-status-danger">{st.error}</p>
										{/if}
									</div>

									<div class="flex shrink-0 items-center gap-1.5">
										{#if st?.state === 'installing'}
											<Loader2 class="size-4 animate-spin text-primary" />
										{:else if st?.state === 'done'}
											<CheckCircle2 class="size-4 text-status-ok" />
										{:else if st?.state === 'error'}
											<XCircle class="size-4 text-status-danger" />
										{/if}
										<Button
											size="icon"
											variant="ghost"
											class="size-7 text-muted-foreground hover:text-status-danger"
											disabled={installing}
											onclick={() => removeReviewItem(item)}
											title="Remove"
										>
											<Trash2 class="size-3.5" />
										</Button>
									</div>
								</div>
							{/each}
						</div>
					{/if}
				{/if}
			</div>
		{/if}

		<!-- Footer -->
		<footer class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t bg-muted/20 px-4 py-3 sm:px-5">
			{#if step === 'browse'}
				<div class="flex items-center gap-2 text-xs text-muted-foreground">
					<span class="tabular font-medium text-foreground">{cart.size}</span>
					<span>{cart.size === 1 ? 'mod' : 'mods'} selected</span>
					{#if cart.size > 0}
						<Button size="sm" variant="ghost" class="h-7 px-2 text-xs" onclick={() => cart.clear()}>
							Clear
						</Button>
					{/if}
				</div>
				<div class="flex items-center gap-2">
					<Button size="sm" variant="outline" onclick={() => (open = false)}>Cancel</Button>
					<Button size="sm" disabled={cart.size === 0} onclick={enterReviewStep}>
						Review & Confirm ({cart.size})
					</Button>
				</div>
			{:else}
				<Button
					size="sm"
					variant="outline"
					disabled={installing}
					onclick={() => (step = 'browse')}
				>
					Back to Browse
				</Button>
				<div class="flex items-center gap-2">
					{#if installing}
						<Button
							size="sm"
							variant="outline"
							disabled={cancelRequested}
							onclick={() => (cancelRequested = true)}
						>
							{cancelRequested ? 'Stopping...' : 'Stop remaining'}
						</Button>
					{:else}
						<Button size="sm" variant="outline" onclick={() => (open = false)}>Cancel</Button>
					{/if}
					<Button
						size="sm"
						disabled={installing || resolvingPlan || checkedPlanItems.length === 0}
						onclick={runInstall}
					>
						{#if installing}
							<Loader2 class="size-3.5 animate-spin" />
							Installing...
						{:else if failedPlanCount > 0}
							Retry failed ({failedPlanCount})
						{:else}
							Confirm & Install ({checkedPlanItems.length})
						{/if}
					</Button>
				</div>
			{/if}
		</footer>
	</DialogContent>
</Dialog>
