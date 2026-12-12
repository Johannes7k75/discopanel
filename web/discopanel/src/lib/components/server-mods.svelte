<script lang="ts">
	import { SvelteMap } from 'svelte/reactivity';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Input } from '$lib/components/ui/input';
	import { Switch } from '$lib/components/ui/switch';
	import { Progress } from '$lib/components/ui/progress';
	import { EmptyState, ConfirmDialog } from '$lib/components/app';
	import AddModDialog from '$lib/components/mods/AddModDialog.svelte';
	import ModIdentifyDialog from '$lib/components/mods/ModIdentifyDialog.svelte';
	import ModVersionDialog from '$lib/components/mods/ModVersionDialog.svelte';
	import ModUpdatesDialog from '$lib/components/mods/ModUpdatesDialog.svelte';
	import {
		providerLabel,
		releaseLabel,
		releaseToneClass,
		restartHint
	} from '$lib/components/mods/mod-helpers';
	import {
		ArrowUp,
		ArrowUpDown,
		Download,
		ExternalLink,
		Loader2,
		Package,
		Pin,
		PinOff,
		Plus,
		RefreshCw,
		ScanSearch,
		Search,
		Trash2,
		Upload,
		X
	} from '@lucide/svelte';
	import { rpcClient, rpcErrorMessage, silentCallOptions } from '$lib/api/rpc-client';
	import { modsDirectoryFor } from '$lib/stores/loaders';
	import { notify } from '$lib/stores/activity.svelte';
	import { TONE_BADGE } from '$lib/server-status';
	import { ReleaseType, type Server, type Mod } from '$lib/proto/discopanel/v1/storage_pb';
	import type {
		CheckModUpdatesResponse,
		GetModCatalogContextResponse,
		ModUpdateCandidate
	} from '$lib/proto/discopanel/v1/mod_pb';
	import { formatBytes } from '$lib/utils';
	import { formatDate } from '$lib/utils/time';
	import { uploadFile, cancelUpload, type UploadProgress } from '$lib/utils/chunked-upload';

	interface Props {
		server: Server;
		active?: boolean;
	}

	let { server, active = false }: Props = $props();

	let mods = $state<Mod[]>([]);
	let catalogContext = $state<GetModCatalogContextResponse | null>(null);
	let loading = $state(true);
	let uploading = $state(false);
	let identifying = $state(false);
	let checkingUpdates = $state(false);
	let lastUpdateCheck = $state<CheckModUpdatesResponse | null>(null);
	let updatesByModId = new SvelteMap<string, ModUpdateCandidate>();
	let uploadProgress = $state<UploadProgress | null>(null);
	let currentUploadFilename = $state('');
	let uploadAbortController = $state<AbortController | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);
	let deleteTarget = $state<Mod | null>(null);
	let deleteOpen = $state(false);
	let addModOpen = $state(false);
	let updatesOpen = $state(false);
	let identifyTarget = $state<Mod | null>(null);
	let identifyOpen = $state(false);
	let versionTarget = $state<Mod | null>(null);
	let versionRecommended = $state<ModUpdateCandidate | null>(null);
	let versionOpen = $state(false);
	let filterText = $state('');
	let dragActive = $state(false);

	let hasLoaded = false;
	let previousServerId = $state(server.id);

	// Registry decides mods vs plugins, never a loader list
	let modsDirectory = $state('mods');
	$effect(() => {
		modsDirectoryFor(server.modLoader).then((dir) => (modsDirectory = dir));
	});

	// Reset state when server changes
	$effect(() => {
		if (server.id !== previousServerId) {
			previousServerId = server.id;
			mods = [];
			catalogContext = null;
			loading = true;
			uploading = false;
			identifying = false;
			checkingUpdates = false;
			lastUpdateCheck = null;
			updatesByModId.clear();
			identifyTarget = null;
			identifyOpen = false;
			versionTarget = null;
			versionRecommended = null;
			versionOpen = false;
			filterText = '';
			hasLoaded = false;
		}
	});

	$effect(() => {
		if (active && !hasLoaded) {
			hasLoaded = true;
			loadMods();
		}
	});

	async function loadMods() {
		try {
			loading = true;
			const [modsRes, ctxRes] = await Promise.all([
				rpcClient.mod.listMods({ serverId: server.id }),
				rpcClient.mod
					.getModCatalogContext({ serverId: server.id }, silentCallOptions)
					.catch(() => null)
			]);
			mods = modsRes.mods;
			catalogContext = ctxRes;
			if (updatesByModId.size > 0) {
				const byId: Record<string, Mod> = {};
				for (const item of modsRes.mods) {
					byId[item.id] = item;
				}
				for (const [modId, candidate] of [...updatesByModId.entries()]) {
					const m = byId[modId];
					if (
						!m?.indexMeta ||
						m.indexMeta.pinned ||
						m.indexMeta.versionId === candidate.targetVersionId
					) {
						updatesByModId.delete(modId);
					}
				}
				if (lastUpdateCheck) {
					lastUpdateCheck = {
						...lastUpdateCheck,
						updates: lastUpdateCheck.updates.filter((u) => updatesByModId.has(u.modId)),
						unindexedCount: modsRes.mods.filter((m) => !m.indexMeta).length,
						pinnedCount: modsRes.mods.filter((m) => m.indexMeta?.pinned).length
					};
				}
			}
		} catch {
			if (canHaveMods()) {
				notify.error('Failed to load mods');
			}
		} finally {
			loading = false;
		}
	}

	async function checkUpdatesInline() {
		checkingUpdates = true;
		try {
			const res = await rpcClient.mod.checkModUpdates(
				{ serverId: server.id, includeUnstable: false },
				silentCallOptions
			);
			updatesByModId.clear();
			for (const u of res.updates) {
				updatesByModId.set(u.modId, u);
			}
			lastUpdateCheck = res;
			if (res.updates.length > 0) {
				notify.success(
					`${res.updates.length} ${res.updates.length === 1 ? 'update' : 'updates'} available`,
					{
						description:
							res.unindexedCount > 0
								? `${res.unindexedCount} unindexed ${res.unindexedCount === 1 ? 'mod' : 'mods'} skipped`
								: undefined
					}
				);
			} else {
				notify.info('All indexed mods are up to date', {
					description:
						res.unindexedCount > 0
							? `${res.unindexedCount} unindexed ${res.unindexedCount === 1 ? 'mod' : 'mods'} cannot be checked until identified`
							: undefined
				});
			}
		} catch (err) {
			notify.error(rpcErrorMessage(err, 'Failed to check for mod updates'));
		} finally {
			checkingUpdates = false;
		}
	}

	async function identifyUnindexedMods() {
		identifying = true;
		try {
			const res = await rpcClient.mod.identifyMods({ serverId: server.id }, silentCallOptions);
			notify.success(
				`Identified ${res.identifiedCount} ${res.identifiedCount === 1 ? 'mod' : 'mods'}`,
				{
					description:
						res.unmatchedCount > 0
							? `${res.unmatchedCount} could not be matched on Modrinth or CurseForge`
							: undefined
				}
			);
			lastUpdateCheck = null;
			await loadMods();
		} catch (err) {
			notify.error(rpcErrorMessage(err, 'Failed to identify mods'));
		} finally {
			identifying = false;
		}
	}

	async function uploadFiles(fileList: FileList | File[]) {
		const files = Array.from(fileList).filter(
			(f) => f.name.endsWith('.jar') || f.name.endsWith('.zip')
		);
		if (files.length === 0) {
			notify.error('Only .jar and .zip files are supported');
			return;
		}

		uploading = true;
		uploadAbortController = new AbortController();

		try {
			const superseded: string[] = [];
			for (const file of files) {
				currentUploadFilename = file.name;
				uploadProgress = null;

				const result = await uploadFile(file, {
					onProgress: (progress) => {
						uploadProgress = progress;
					},
					signal: uploadAbortController.signal
				});

				const imported = await rpcClient.mod.importUploadedMod({
					serverId: server.id,
					uploadSessionId: result.sessionId
				});
				superseded.push(...imported.superseded);
			}
			const hint = restartHint(server);
			notify.success(`Uploaded ${files.length} ${files.length === 1 ? 'file' : 'files'}`, {
				description: superseded.length
					? `Disabled ${superseded.join(', ')} for the same mod`
					: hint
			});
			lastUpdateCheck = null;
			await loadMods();
		} catch (error: unknown) {
			if (error instanceof Error && error.message === 'Upload cancelled') {
				notify.info('Upload cancelled');
			} else {
				notify.error('Failed to upload mod');
			}
		} finally {
			uploading = false;
			uploadProgress = null;
			currentUploadFilename = '';
			uploadAbortController = null;
		}
	}

	async function handleFileSelect(event: Event) {
		const input = event.target as HTMLInputElement;
		if (!input.files || input.files.length === 0) return;
		await uploadFiles(input.files);
		input.value = '';
	}

	function handleDrop(e: DragEvent) {
		e.preventDefault();
		dragActive = false;
		if (!canHaveMods() || uploading) return;
		if (e.dataTransfer?.files?.length) {
			uploadFiles(e.dataTransfer.files);
		}
	}

	function cancelCurrentUpload() {
		if (uploadAbortController) {
			uploadAbortController.abort();
		}
		if (uploadProgress?.sessionId) {
			cancelUpload(uploadProgress.sessionId).catch(() => {});
		}
	}

	async function toggleMod(mod: Mod) {
		try {
			await rpcClient.mod.updateMod({
				serverId: server.id,
				modId: mod.id,
				enabled: !mod.enabled
			});
			notify.success(`Mod ${!mod.enabled ? 'enabled' : 'disabled'}`, {
				description: restartHint(server)
			});
			await loadMods();
		} catch {
			notify.error('Failed to toggle mod');
		}
	}

	async function togglePin(mod: Mod) {
		if (!mod.indexMeta) return;
		const nextPinned = !mod.indexMeta.pinned;
		try {
			await rpcClient.mod.updateMod({
				serverId: server.id,
				modId: mod.id,
				pinned: nextPinned
			});
			notify.success(nextPinned ? `Pinned ${mod.displayName}` : `Unpinned ${mod.displayName}`);
			await loadMods();
		} catch {
			notify.error('Failed to update pin state');
		}
	}

	function openVersionPicker(mod: Mod, recommended: ModUpdateCandidate | null = null) {
		versionTarget = mod;
		versionRecommended = recommended;
		versionOpen = true;
	}

	function openIdentifyDialog(mod: Mod) {
		identifyTarget = mod;
		identifyOpen = true;
	}

	function requestDelete(mod: Mod) {
		deleteTarget = mod;
		deleteOpen = true;
	}

	async function confirmDelete() {
		if (!deleteTarget) return;
		try {
			await rpcClient.mod.deleteMod({
				serverId: server.id,
				modId: deleteTarget.id
			});
			notify.success('Mod deleted', { description: restartHint(server) });
			await loadMods();
		} catch {
			notify.error('Failed to delete mod');
		}
	}

	async function downloadMod(mod: Mod) {
		try {
			const dir = mod.enabled ? getModsDirectory() : `${getModsDirectory()}_disabled`;
			const response = await rpcClient.file.getFile({
				serverId: server.id,
				path: `${dir}/${mod.fileName}`
			});
			const blob = new Blob([new Uint8Array(response.content)]);
			const url = URL.createObjectURL(blob);
			const a = document.createElement('a');
			a.href = url;
			a.download = mod.fileName;
			a.click();
			URL.revokeObjectURL(url);
		} catch {
			notify.error('Failed to download mod');
		}
	}

	function getModsDirectory(): string {
		return modsDirectory;
	}

	function canHaveMods(): boolean {
		return modsDirectory !== '';
	}

	let dirLabel = $derived(modsDirectory === 'plugins' ? 'Plugins' : 'Mods');
	let supportsCatalog = $derived(catalogContext?.supportsCatalog ?? false);
	let enabledCount = $derived(mods.filter((m) => m.enabled).length);
	let unindexedCount = $derived(mods.filter((m) => !m.indexMeta).length);

	let visibleMods = $derived.by(() => {
		if (!filterText.trim()) return mods;
		const q = filterText.trim().toLowerCase();
		return mods.filter(
			(m) =>
				m.displayName.toLowerCase().includes(q) ||
				m.fileName.toLowerCase().includes(q) ||
				m.modId.toLowerCase().includes(q) ||
				(m.indexMeta?.slug.toLowerCase().includes(q) ?? false)
		);
	});
</script>

<div
	role="region"
	aria-label="{dirLabel} upload area"
	ondragover={(e) => {
		e.preventDefault();
		if (canHaveMods() && !uploading) dragActive = true;
	}}
	ondragleave={(e) => {
		if (e.currentTarget === e.target) dragActive = false;
	}}
	ondrop={handleDrop}
	class="relative flex min-h-0 flex-1 flex-col"
>
	{#if dragActive}
		<div
			class="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-xl border-2 border-dashed border-primary bg-primary/5 backdrop-blur-[1px]"
		>
			<div class="flex items-center gap-2 text-sm font-medium text-primary">
				<Upload class="size-4" />
				Drop .jar or .zip files to upload
			</div>
		</div>
	{/if}

	<section class="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border bg-card">
		<header
			class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b bg-muted/30 px-4 py-3"
		>
			<div class="min-w-0">
				<h3 class="text-sm font-semibold">{dirLabel}</h3>
				<p class="mt-0.5 text-xs text-muted-foreground">
					{canHaveMods()
						? `Files in ${getModsDirectory()}/. Disabled entries are renamed, not removed.`
						: 'This server type does not support mods'}
				</p>
			</div>
			{#if canHaveMods()}
				<div class="flex shrink-0 flex-wrap items-center gap-2">
					{#if mods.length > 0}
						<span class="tabular text-xs text-muted-foreground">
							{enabledCount}/{mods.length} enabled
						</span>
					{/if}
					{#if supportsCatalog}
						{#if mods.length > 0 && unindexedCount > 0}
							<Button
								variant="outline"
								size="sm"
								onclick={identifyUnindexedMods}
								disabled={identifying || uploading}
								title="Identify unindexed mods via Modrinth & CurseForge hashes"
							>
								{#if identifying}
									<Loader2 class="size-4 animate-spin" />
								{:else}
									<ScanSearch class="size-4" />
								{/if}
								Identify ({unindexedCount})
							</Button>
						{/if}
						{#if mods.length > 0}
							<Button
								variant="outline"
								size="sm"
								onclick={checkUpdatesInline}
								disabled={checkingUpdates || uploading}
								title="Check indexed mods for available updates"
							>
								{#if checkingUpdates}
									<Loader2 class="size-4 animate-spin" />
								{:else}
									<RefreshCw class="size-4" />
								{/if}
								Check Updates
							</Button>
							<Button
								variant="outline"
								size="sm"
								onclick={() => (updatesOpen = true)}
								disabled={checkingUpdates || uploading}
								title="Review and apply all available mod updates"
							>
								<ArrowUp class="size-4 {updatesByModId.size > 0 ? 'text-status-warn' : ''}" />
								Update all mods
								{#if updatesByModId.size > 0}
									<Badge variant="outline" class="ml-0.5 px-1.5 py-0 text-[10px] {TONE_BADGE.warn}">
										{updatesByModId.size}
									</Badge>
								{/if}
							</Button>
						{/if}
						<Button size="sm" onclick={() => (addModOpen = true)} disabled={uploading}>
							<Plus class="size-4" />
							Add Mod
						</Button>
					{/if}
					<Button
						variant={supportsCatalog ? 'outline' : 'default'}
						onclick={() => fileInput?.click()}
						disabled={uploading}
						size="sm"
					>
						{#if uploading}
							<Loader2 class="size-4 animate-spin" />
						{:else}
							<Upload class="size-4" />
						{/if}
						Upload
					</Button>
					<input
						bind:this={fileInput}
						type="file"
						multiple
						accept=".jar,.zip"
						onchange={handleFileSelect}
						class="hidden"
					/>
				</div>
			{/if}
		</header>

		{#if uploading && uploadProgress}
			<div class="shrink-0 border-b px-4 py-3">
				<div class="mb-2 flex items-center justify-between">
					<span class="truncate text-sm text-muted-foreground">
						Uploading {currentUploadFilename}
					</span>
					<div class="flex shrink-0 items-center gap-2">
						<span class="tabular text-sm text-muted-foreground">
							{uploadProgress.percentComplete.toFixed(0)}%
						</span>
						<Button
							size="icon"
							variant="ghost"
							class="size-6"
							onclick={cancelCurrentUpload}
							title="Cancel upload"
						>
							<X class="size-4" />
						</Button>
					</div>
				</div>
				<Progress value={uploadProgress.percentComplete} class="h-1.5" />
				<p class="tabular mt-1 text-xs text-muted-foreground">
					{formatBytes(uploadProgress.bytesUploaded)} / {formatBytes(uploadProgress.totalBytes)}
				</p>
			</div>
		{/if}

		{#if !canHaveMods()}
			<div class="flex min-h-0 flex-1 flex-col justify-center">
				<EmptyState
					icon={Package}
					title="No mod support"
					description="Vanilla servers run without mods. Switch the server to a modded loader to install some."
				/>
			</div>
		{:else if loading}
			<div class="flex min-h-0 flex-1 items-center justify-center">
				<Loader2 class="size-8 animate-spin text-muted-foreground" />
			</div>
		{:else if mods.length === 0}
			<div class="flex min-h-0 flex-1 flex-col justify-center">
				<EmptyState
					icon={Package}
					title="No {dirLabel.toLowerCase()} installed"
					description={supportsCatalog
						? 'Browse Modrinth & CurseForge to add mods, or upload .jar files directly.'
						: 'Upload .jar or .zip files, or drag and drop them anywhere here.'}
				>
					<div class="flex flex-wrap items-center justify-center gap-2">
						{#if supportsCatalog}
							<Button size="sm" onclick={() => (addModOpen = true)} disabled={uploading}>
								<Plus class="size-4" />
								Add Mod
							</Button>
						{/if}
						<Button
							variant={supportsCatalog ? 'outline' : 'default'}
							onclick={() => fileInput?.click()}
							disabled={uploading}
							size="sm"
						>
							<Upload class="size-4" />
							Upload
						</Button>
					</div>
				</EmptyState>
			</div>
		{:else}
			{#if mods.length > 6}
				<div class="shrink-0 border-b px-4 py-2.5">
					<div class="relative max-w-xs">
						<Search
							class="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
						/>
						<Input
							placeholder="Filter {dirLabel.toLowerCase()}..."
							class="h-8 pl-8"
							bind:value={filterText}
						/>
					</div>
				</div>
			{/if}

			{#if visibleMods.length === 0}
				<p class="flex min-h-0 flex-1 items-center justify-center text-sm text-muted-foreground">
					No {dirLabel.toLowerCase()} match "{filterText}"
				</p>
			{:else}
				<div class="min-h-0 flex-1 overflow-y-auto">
					<div class="divide-y">
						{#each visibleMods as mod (mod.id)}
							{@const pendingUpdate = updatesByModId.get(mod.id) ?? null}
							<div
								class="group flex items-center gap-3 px-4 py-2.5 transition-colors hover:bg-accent/40 {mod.enabled
									? ''
									: 'opacity-60'}"
							>
								<Switch
									checked={mod.enabled}
									onCheckedChange={() => toggleMod(mod)}
									title={mod.enabled ? 'Disable' : 'Enable'}
									class="shrink-0"
								/>

								<div class="min-w-0 flex-1">
									<div class="flex flex-wrap items-center gap-2">
										<span class="truncate text-sm font-medium">{mod.displayName}</span>
										{#if mod.indexMeta}
											<Badge variant="outline" class="text-[11px]">
												{providerLabel(mod.indexMeta.provider)}
											</Badge>
										{/if}
										{#if mod.indexMeta?.versionNumber || mod.version}
											<Badge variant="secondary" class="text-xs">
												{mod.indexMeta?.versionNumber || mod.version}
											</Badge>
										{/if}
										{#if mod.indexMeta && mod.indexMeta.releaseType !== ReleaseType.RELEASE && mod.indexMeta.releaseType !== ReleaseType.UNSPECIFIED}
											<Badge
												variant="outline"
												class="text-[11px] {releaseToneClass(mod.indexMeta.releaseType)}"
											>
												{releaseLabel(mod.indexMeta.releaseType)}
											</Badge>
										{/if}
										{#if mod.indexMeta?.pinned}
											<Badge variant="outline" class="text-[11px] {TONE_BADGE.sleep}">
												<Pin class="size-3" />
												Pinned
											</Badge>
										{/if}
										{#if pendingUpdate}
											<button
												type="button"
												onclick={() => openVersionPicker(mod, pendingUpdate)}
												class="inline-flex cursor-pointer items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium transition-colors hover:brightness-110 {TONE_BADGE.warn}"
												title="Update available: {pendingUpdate.targetVersionNumber} — click to update"
											>
												<ArrowUp class="size-3" />
												{pendingUpdate.targetVersionNumber || 'Update'}
											</button>
										{/if}
										{#if !mod.enabled}
											<Badge variant="outline" class="text-xs">Disabled</Badge>
										{/if}
									</div>
									<div
										class="mt-0.5 flex flex-wrap items-center gap-x-3 text-xs text-muted-foreground"
									>
										<span class="truncate font-mono">{mod.fileName}</span>
										<span class="tabular shrink-0">{formatBytes(Number(mod.fileSize))}</span>
										{#if mod.uploadedAt}
											<span class="shrink-0">{formatDate(mod.uploadedAt)}</span>
										{/if}
									</div>
									{#if mod.modId}
										<p class="mt-1 line-clamp-1 text-xs text-muted-foreground">
											{mod.modId}{mod.version ? ` ${mod.version}` : ''}
										</p>
									{/if}
								</div>

								{#if !mod.indexMeta && supportsCatalog}
									<Button
										size="sm"
										variant="outline"
										class="h-7 shrink-0 gap-1 px-2 text-xs"
										onclick={() => openIdentifyDialog(mod)}
										title="Identify by hash or link manually to Modrinth / CurseForge"
									>
										<ScanSearch class="size-3.5" />
										Identify
									</Button>
								{/if}

								<div
									class="flex shrink-0 items-center gap-1 opacity-60 transition-opacity group-hover:opacity-100"
								>
									{#if mod.indexMeta?.websiteUrl}
										<Button
											size="icon"
											variant="ghost"
											class="size-8"
											href={mod.indexMeta.websiteUrl}
											target="_blank"
											rel="noopener noreferrer"
											title="Open project page"
										>
											<ExternalLink class="size-4" />
										</Button>
									{/if}
									{#if mod.indexMeta && supportsCatalog}
										<Button
											size="icon"
											variant="ghost"
											class="size-8 {pendingUpdate
												? 'bg-status-warn/10 text-status-warn hover:bg-status-warn/20 hover:text-status-warn'
												: ''}"
											onclick={() => openVersionPicker(mod, pendingUpdate)}
											title={pendingUpdate
												? `Update available (${pendingUpdate.targetVersionNumber}) — change version`
												: 'Change version (update / downgrade)'}
										>
											{#if pendingUpdate}
												<ArrowUp class="size-4 text-status-warn" />
											{:else}
												<ArrowUpDown class="size-4" />
											{/if}
										</Button>
										<Button
											size="icon"
											variant="ghost"
											class="size-8"
											onclick={() => togglePin(mod)}
											title={mod.indexMeta.pinned ? 'Unpin version' : 'Pin version'}
										>
											{#if mod.indexMeta.pinned}
												<PinOff class="size-4 text-status-sleep" />
											{:else}
												<Pin class="size-4" />
											{/if}
										</Button>
									{/if}
									<Button
										size="icon"
										variant="ghost"
										class="size-8"
										onclick={() => downloadMod(mod)}
										title="Download"
									>
										<Download class="size-4" />
									</Button>
									<Button
										size="icon"
										variant="ghost"
										class="size-8 text-status-danger hover:bg-status-danger/10 hover:text-status-danger"
										onclick={() => requestDelete(mod)}
										title="Delete"
									>
										<Trash2 class="size-4" />
									</Button>
								</div>
							</div>
						{/each}
					</div>
				</div>
			{/if}
		{/if}
	</section>
</div>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete {deleteTarget?.displayName ?? 'mod'}?"
	description="The file is removed from the server. This cannot be undone."
	confirmLabel="Delete"
	destructive
	onConfirm={confirmDelete}
/>

{#if supportsCatalog}
	<AddModDialog
		bind:open={addModOpen}
		{server}
		{catalogContext}
		onInstalled={() => {
			lastUpdateCheck = null;
			return loadMods();
		}}
	/>
	<ModVersionDialog
		bind:open={versionOpen}
		{server}
		mod={versionTarget}
		{catalogContext}
		recommendedUpdate={versionRecommended}
		onUpdated={loadMods}
	/>
	<ModUpdatesDialog
		bind:open={updatesOpen}
		{server}
		initialCheck={lastUpdateCheck}
		onUpdated={loadMods}
	/>
	<ModIdentifyDialog
		bind:open={identifyOpen}
		{server}
		mod={identifyTarget}
		{catalogContext}
		onLinked={() => {
			lastUpdateCheck = null;
			return loadMods();
		}}
	/>
{/if}
