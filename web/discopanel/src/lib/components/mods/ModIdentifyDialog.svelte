<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { debounce } from 'lodash-es';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Input } from '$lib/components/ui/input';
	import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
	import { Select, SelectContent, SelectItem, SelectTrigger } from '$lib/components/ui/select';
	import { Dialog, DialogContent } from '$lib/components/ui/dialog';
	import { EmptyState } from '$lib/components/app';
	import { rpcClient, rpcErrorMessage, silentCallOptions } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import { formatDate } from '$lib/utils/time';
	import { ModProvider, type Server, type Mod } from '$lib/proto/discopanel/v1/storage_pb';
	import {
		ModSearchSort,
		type CatalogMod,
		type CatalogModVersion,
		type GetModCatalogContextResponse,
		type IdentifiedModMatch
	} from '$lib/proto/discopanel/v1/mod_pb';
	import { formatCompactCount, providerLabel, releaseLabel, releaseToneClass } from './mod-helpers';
	import {
		AlertCircle,
		ArrowLeft,
		Check,
		Download,
		ExternalLink,
		Info,
		Link2,
		Loader2,
		Package,
		Search,
		Settings,
		X
	} from '@lucide/svelte';

	interface Props {
		open: boolean;
		server: Server;
		mod: Mod | null;
		catalogContext: GetModCatalogContextResponse | null;
		onLinked: () => Promise<void> | void;
	}

	let { open = $bindable(false), server, mod, catalogContext, onLinked }: Props = $props();

	let mode = $state<'auto' | 'manual'>('auto');
	let identifying = $state(false);
	let identifyError = $state('');
	let matches = $state<IdentifiedModMatch[]>([]);
	let noAutoMatch = $state(false);

	// Manual search & link state
	let selectedProvider = $state<ModProvider>(ModProvider.MODRINTH);
	let query = $state('');
	let searchLoading = $state(false);
	let searchError = $state('');
	let searchResults = $state<CatalogMod[]>([]);

	let pickedProject = $state<CatalogMod | null>(null);
	let versionsLoading = $state(false);
	let versions = $state<CatalogModVersion[]>([]);
	let selectedVersionId = $state('');

	let linking = $state(false);
	let wasOpen = false;
	let identifySeq = 0;
	let searchSeq = 0;
	let versionSeq = 0;

	let cfAvailable = $derived(catalogContext?.providersAvailable?.['curseforge'] ?? false);
	let cfBlocked = $derived(selectedProvider === ModProvider.CURSEFORGE && !cfAvailable);

	let selectedVersion = $derived(
		versions.find((v) => v.versionId === selectedVersionId) ?? null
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

	function suggestSearchQuery(target: Mod | null): string {
		if (!target) return '';
		if (target.modId) return target.modId.replace(/[_-]+/g, ' ').trim();
		const cleaned = target.displayName
			.replace(/[-_+ ]+(?:mc|fabric|forge|neoforge|quilt)?v?\d[\w.+_-]*$/i, '')
			.replace(/[-_]+/g, ' ')
			.trim();
		return cleaned || target.displayName;
	}

	async function initDialog() {
		mode = 'auto';
		identifying = true;
		identifyError = '';
		matches = [];
		noAutoMatch = false;
		selectedProvider = ModProvider.MODRINTH;
		query = suggestSearchQuery(mod);
		searchResults = [];
		searchError = '';
		pickedProject = null;
		versions = [];
		selectedVersionId = '';
		linking = false;

		if (!mod) {
			identifying = false;
			return;
		}

		const seq = ++identifySeq;
		try {
			const res = await rpcClient.mod.identifyMod(
				{ serverId: server.id, modId: mod.id },
				silentCallOptions
			);
			if (seq !== identifySeq) return;
			matches = res.matches;
			if (res.matches.length === 0) {
				noAutoMatch = true;
				switchToManual();
			}
		} catch (err) {
			if (seq !== identifySeq) return;
			identifyError = rpcErrorMessage(err, 'Hash lookup failed');
		} finally {
			if (seq === identifySeq) identifying = false;
		}
	}

	function switchToManual() {
		mode = 'manual';
		if (searchResults.length === 0 && !searchLoading && !cfBlocked) {
			void runManualSearch();
		}
	}

	async function runManualSearch() {
		if (cfBlocked) {
			searchResults = [];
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
					gameVersion: '',
					modLoader: '',
					sort: query.trim() ? ModSearchSort.RELEVANCE : ModSearchSort.DOWNLOADS,
					serverSideOnly: false,
					page: 1,
					pageSize: 20,
					projectType: catalogContext?.projectType || 'mod'
				},
				silentCallOptions
			);
			if (seq !== searchSeq) return;
			searchResults = res.mods;
			if (res.mods.length > 0 && (!pickedProject || pickedProject.provider !== selectedProvider)) {
				void selectProject(res.mods[0]);
			} else if (res.mods.length === 0) {
				pickedProject = null;
				versions = [];
				selectedVersionId = '';
			}
		} catch (err) {
			if (seq !== searchSeq) return;
			searchError = rpcErrorMessage(err, 'Failed to search mods');
			searchResults = [];
		} finally {
			if (seq === searchSeq) searchLoading = false;
		}
	}

	const debouncedSearch = debounce(() => {
		void runManualSearch();
	}, 350);

	function switchProvider(provider: ModProvider) {
		if (selectedProvider === provider) return;
		debouncedSearch.cancel();
		selectedProvider = provider;
		pickedProject = null;
		versions = [];
		selectedVersionId = '';
		void runManualSearch();
	}

	async function selectProject(proj: CatalogMod) {
		const seq = ++versionSeq;
		pickedProject = proj;
		versions = [];
		selectedVersionId = '';
		versionsLoading = true;
		try {
			const res = await rpcClient.mod.getCatalogModVersions(
				{
					serverId: server.id,
					provider: proj.provider,
					projectId: proj.projectId,
					gameVersion: '',
					modLoader: '',
					includeAllVersions: true
				},
				silentCallOptions
			);
			if (seq !== versionSeq) return;
			versions = res.versions;

			// Auto-match by exact jar filename or declared jar version, else pick newest
			const exactFile = mod
				? res.versions.find((v) => v.fileName.toLowerCase() === mod.fileName.toLowerCase())
				: undefined;
			const exactVer =
				!exactFile && mod?.version
					? res.versions.find((v) => v.versionNumber === mod.version)
					: undefined;
			selectedVersionId = exactFile?.versionId ?? exactVer?.versionId ?? res.versions[0]?.versionId ?? '';
		} catch {
			if (seq !== versionSeq) return;
		} finally {
			if (seq === versionSeq) versionsLoading = false;
		}
	}

	async function confirmLink(provider: ModProvider, projectId: string, versionId: string, label: string) {
		if (!mod || linking) return;
		linking = true;
		try {
			await rpcClient.mod.linkMod(
				{
					serverId: server.id,
					modId: mod.id,
					provider,
					projectId,
					versionId
				},
				silentCallOptions
			);
			notify.success(`Linked ${mod.fileName} to ${label}`);
			await onLinked();
			open = false;
		} catch (err) {
			notify.error(rpcErrorMessage(err, 'Failed to link mod'));
		} finally {
			linking = false;
		}
	}

	function handleOpenChange(next: boolean) {
		if (!next && linking) return;
		open = next;
	}
</script>

<Dialog {open} onOpenChange={handleOpenChange}>
	<DialogContent
		showCloseButton={false}
		class="flex h-[82vh] max-h-[740px] w-full max-w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-3xl"
	>
		<header class="flex shrink-0 items-center justify-between gap-3 border-b bg-muted/30 px-4 py-3 sm:px-5">
			<div class="flex min-w-0 items-center gap-2.5">
				{#if mode === 'manual' && matches.length > 0}
					<Button
						size="icon"
						variant="ghost"
						class="size-8 shrink-0"
						disabled={linking}
						onclick={() => (mode = 'auto')}
						title="Back to detected matches"
					>
						<ArrowLeft class="size-4" />
					</Button>
				{/if}
				<div class="min-w-0">
					<h2 class="truncate text-base font-semibold">
						Identify Mod · {mod?.displayName ?? 'Mod'}
					</h2>
					<p class="mt-0.5 truncate font-mono text-xs text-muted-foreground">
						{mod?.fileName ?? ''}
					</p>
				</div>
			</div>

			<div class="flex shrink-0 items-center gap-2">
				{#if mode === 'manual'}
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
					disabled={linking}
					onclick={() => (open = false)}
					title="Close"
				>
					<X class="size-4" />
				</Button>
			</div>
		</header>

		{#if mode === 'auto'}
			<div class="min-h-0 flex-1 space-y-4 overflow-y-auto p-4 sm:p-5">
				{#if identifying}
					<div class="flex h-full min-h-[220px] flex-col items-center justify-center gap-2 text-sm text-muted-foreground">
						<Loader2 class="size-6 animate-spin" />
						Checking Modrinth & CurseForge hashes...
					</div>
				{:else if identifyError}
					<Alert variant="destructive">
						<AlertCircle class="size-4" />
						<AlertTitle>Hash lookup failed</AlertTitle>
						<AlertDescription class="space-y-2">
							<p>{identifyError}</p>
							<Button size="sm" variant="outline" onclick={switchToManual}>
								<Search class="size-3.5" />
								Search & Link Manually
							</Button>
						</AlertDescription>
					</Alert>
				{:else if matches.length > 0}
					<Alert>
						<Info class="size-4" />
						<AlertDescription class="text-xs">
							We found {matches.length === 1 ? 'a hash match' : `${matches.length} hash matches`} for
							this jar. Confirm to save <code>.index</code> metadata, or search manually if this is
							not the right project.
						</AlertDescription>
					</Alert>

					<div class="space-y-2.5">
						{#each matches as m (`${m.provider}:${m.projectId}:${m.versionId}`)}
							<div class="flex flex-wrap items-center gap-3 rounded-lg border bg-card p-3.5">
								{#if m.iconUrl}
									<img
										src={m.iconUrl}
										alt={m.name}
										class="size-11 shrink-0 rounded-md border object-cover"
									/>
								{:else}
									<div
										class="flex size-11 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground"
									>
										<Package class="size-5" />
									</div>
								{/if}

								<div class="min-w-0 flex-1 space-y-1">
									<div class="flex flex-wrap items-center gap-1.5">
										<span class="text-sm font-semibold">{m.name}</span>
										<Badge variant="secondary" class="text-[11px]">
											{providerLabel(m.provider)}
										</Badge>
										{#if m.versionNumber}
											<Badge variant="outline" class="text-[11px]">{m.versionNumber}</Badge>
										{/if}
										<Badge variant="outline" class="text-[10px] {releaseToneClass(m.releaseType)}">
											{releaseLabel(m.releaseType)}
										</Badge>
									</div>
									<div class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
										{#if m.author}
											<span>by {m.author}</span>
										{/if}
										{#if m.fileName}
											<span class="truncate font-mono">{m.fileName}</span>
										{/if}
									</div>
								</div>

								<div class="flex shrink-0 items-center gap-1.5">
									{#if m.websiteUrl}
										<Button
											size="icon"
											variant="ghost"
											class="size-8"
											href={m.websiteUrl}
											target="_blank"
											rel="noopener noreferrer"
											title="Open project page"
										>
											<ExternalLink class="size-4" />
										</Button>
									{/if}
									<Button
										size="sm"
										disabled={linking}
										onclick={() => confirmLink(m.provider, m.projectId, m.versionId, m.name)}
									>
										{#if linking}
											<Loader2 class="size-3.5 animate-spin" />
										{:else}
											<Check class="size-3.5" />
										{/if}
										Confirm & Link
									</Button>
								</div>
							</div>
						{/each}
					</div>
				{/if}
			</div>

			<footer class="flex shrink-0 items-center justify-between gap-2 border-t bg-muted/20 px-4 py-3 sm:px-5">
				<span class="text-xs text-muted-foreground">Not the right mod?</span>
				<div class="flex items-center gap-2">
					<Button size="sm" variant="outline" disabled={linking} onclick={() => (open = false)}>
						Cancel
					</Button>
					<Button size="sm" variant="secondary" disabled={linking || identifying} onclick={switchToManual}>
						<Search class="size-3.5" />
						Search & Link Manually
					</Button>
				</div>
			</footer>
		{:else}
			<div class="flex min-h-0 flex-1 flex-col overflow-hidden">
				{#if noAutoMatch}
					<div class="shrink-0 border-b bg-muted/20 px-4 py-2 text-xs text-muted-foreground sm:px-5">
						No exact hash match found on Modrinth or CurseForge. Search below to link this mod
						manually.
					</div>
				{/if}

				<div class="flex shrink-0 items-center gap-2 border-b px-4 py-2.5 sm:px-5">
					<div class="relative flex-1">
						<Search class="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
						<Input
							type="search"
							placeholder="Search {providerLabel(selectedProvider)}..."
							class="h-8 pl-8 text-sm"
							bind:value={query}
							oninput={() => debouncedSearch()}
							onkeydown={(e) => {
								if (e.key === 'Enter') {
									debouncedSearch.cancel();
									void runManualSearch();
								}
							}}
						/>
					</div>
					<Button
						size="sm"
						variant="outline"
						class="h-8 text-xs"
						disabled={searchLoading || cfBlocked}
						onclick={() => {
							debouncedSearch.cancel();
							void runManualSearch();
						}}
					>
						Search
					</Button>
				</div>

				{#if cfBlocked}
					<div class="p-4 sm:p-5">
						<Alert>
							<AlertCircle class="size-4" />
							<AlertTitle>CurseForge API key required</AlertTitle>
							<AlertDescription class="space-y-2">
								<p>
									Configure a CurseForge API key in Settings to search CurseForge while the
									DiscoPanel index is disabled.
								</p>
								<Button size="sm" variant="outline" href="{resolve('/settings')}#cfApiKey">
									<Settings class="size-3.5" />
									Configure in Settings
								</Button>
							</AlertDescription>
						</Alert>
					</div>
				{:else}
					<div class="grid min-h-0 flex-1 grid-cols-1 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
						<!-- Search Hits -->
						<div class="min-h-0 overflow-y-auto border-b md:border-r md:border-b-0">
							{#if searchLoading}
								<div class="flex h-full min-h-[180px] items-center justify-center p-6 text-sm text-muted-foreground">
									<Loader2 class="mr-2 size-4 animate-spin" />
									Searching...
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
								<div class="flex h-full min-h-[180px] items-center justify-center p-4">
									<EmptyState
										icon={Package}
										title="No matching mods"
										description="Try a shorter search term or switch providers."
									/>
								</div>
							{:else}
								<div class="divide-y">
									{#each searchResults as proj (`${proj.provider}:${proj.projectId}`)}
										{@const isPicked =
											pickedProject?.provider === proj.provider &&
											pickedProject?.projectId === proj.projectId}
										<button
											type="button"
											class="flex w-full items-start gap-2.5 px-4 py-2.5 text-left transition-colors hover:bg-accent/40 {isPicked
												? 'bg-accent/60'
												: ''}"
											onclick={() => selectProject(proj)}
										>
											{#if proj.iconUrl}
												<img
													src={proj.iconUrl}
													alt={proj.name}
													loading="lazy"
													class="size-9 shrink-0 rounded-md border object-cover"
												/>
											{:else}
												<div
													class="flex size-9 shrink-0 items-center justify-center rounded-md border bg-muted/40 text-muted-foreground"
												>
													<Package class="size-4" />
												</div>
											{/if}
											<div class="min-w-0 flex-1">
												<div class="truncate text-sm font-medium">{proj.name}</div>
												<p class="mt-0.5 line-clamp-1 text-xs text-muted-foreground">
													{proj.summary}
												</p>
												<div class="mt-0.5 flex items-center gap-2 text-[11px] text-muted-foreground">
													{#if proj.author}
														<span class="truncate">by {proj.author}</span>
													{/if}
													<span class="tabular inline-flex shrink-0 items-center gap-1">
														<Download class="size-3" />
														{formatCompactCount(proj.downloads)}
													</span>
												</div>
											</div>
										</button>
									{/each}
								</div>
							{/if}
						</div>

						<!-- Link Configuration -->
						<div class="flex min-h-0 flex-col bg-muted/10">
							{#if !pickedProject}
								<div class="flex flex-1 items-center justify-center p-6 text-center text-xs text-muted-foreground">
									Select a project on the left to link it with <span class="ml-1 font-mono">{mod?.fileName}</span>.
								</div>
							{:else}
								<div class="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
									<div class="flex items-start gap-3">
										{#if pickedProject.iconUrl}
											<img
												src={pickedProject.iconUrl}
												alt={pickedProject.name}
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
											<div class="flex items-center gap-2">
												<h3 class="truncate text-sm font-semibold">{pickedProject.name}</h3>
												{#if pickedProject.websiteUrl}
													<Button
														size="icon"
														variant="ghost"
														class="size-6 shrink-0 text-muted-foreground hover:text-foreground"
														href={pickedProject.websiteUrl}
														target="_blank"
														rel="noopener noreferrer"
														title="Open project page"
													>
														<ExternalLink class="size-3.5" />
													</Button>
												{/if}
											</div>
											<p class="mt-0.5 text-xs text-muted-foreground">
												{pickedProject.summary}
											</p>
										</div>
									</div>

									<div class="space-y-1.5 rounded-lg border bg-card p-3">
										<span class="text-xs font-medium">Installed Version Match</span>
										{#if versionsLoading}
											<div class="flex items-center gap-2 py-1 text-xs text-muted-foreground">
												<Loader2 class="size-3.5 animate-spin" />
												Loading versions...
											</div>
										{:else}
											<Select
												type="single"
												value={selectedVersionId}
												onValueChange={(v: string | undefined) => {
													selectedVersionId = v ?? '';
												}}
											>
												<SelectTrigger class="h-8 w-full text-xs">
													<span class="truncate">
														{#if selectedVersion}
															{selectedVersion.versionNumber || selectedVersion.name}
															({releaseLabel(selectedVersion.releaseType)})
														{:else}
															Project only (unknown version)
														{/if}
													</span>
												</SelectTrigger>
												<SelectContent>
													<SelectItem value="">Project only (unknown version)</SelectItem>
													{#each versions as ver (ver.versionId)}
														<SelectItem value={ver.versionId}>
															{ver.versionNumber || ver.name} · {releaseLabel(ver.releaseType)} ·
															{formatDate(ver.fileDate)}
														</SelectItem>
													{/each}
												</SelectContent>
											</Select>
											{#if selectedVersion}
												<p class="truncate font-mono text-[11px] text-muted-foreground">
													{selectedVersion.fileName}
												</p>
											{/if}
										{/if}
									</div>

									<p class="text-xs text-muted-foreground">
										Linking only saves <code>.index</code> metadata and does not modify or replace
										your existing <code>.jar</code> file.
									</p>
								</div>
							{/if}
						</div>
					</div>
				{/if}
			</div>

			<footer class="flex shrink-0 items-center justify-end gap-2 border-t bg-muted/20 px-4 py-3 sm:px-5">
				<Button size="sm" variant="outline" disabled={linking} onclick={() => (open = false)}>
					Cancel
				</Button>
				<Button
					size="sm"
					disabled={linking || !pickedProject}
					onclick={() =>
						pickedProject &&
						confirmLink(
							pickedProject.provider,
							pickedProject.projectId,
							selectedVersionId,
							pickedProject.name
						)}
				>
					{#if linking}
						<Loader2 class="size-3.5 animate-spin" />
						Linking...
					{:else}
						<Link2 class="size-3.5" />
						Link Mod
					{/if}
				</Button>
			</footer>
		{/if}
	</DialogContent>
</Dialog>
