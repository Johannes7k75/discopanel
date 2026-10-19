<script lang="ts">
	import { Tween } from 'svelte/motion';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Input } from '$lib/components/ui/input';
	import { Switch } from '$lib/components/ui/switch';
	import { Progress } from '$lib/components/ui/progress';
	import { EmptyState, ConfirmDialog } from '$lib/components/app';
	import AddModDialog from '$lib/components/AddModDialog.svelte';
	import ChooseProviderDialog from '$lib/components/ChooseProviderDialog.svelte';
	import ChangeVersionDialog from '$lib/components/ChangeVersionDialog.svelte';
	import ModInstallToast from '$lib/components/ModInstallToast.svelte';
	import {
		Loader2,
		Upload,
		Download,
		Trash2,
		Package,
		Search,
		X,
		Plus,
		RefreshCw,
		CircleArrowUp,
		ExternalLink,
		History
	} from '@lucide/svelte';
	import { rpcClient } from '$lib/api/rpc-client';
	import { modsDirectoryFor } from '$lib/stores/loaders';
	import { notify } from '$lib/stores/activity.svelte';
	import {
		ModSource,
		type Server,
		type Mod
	} from '$lib/proto/discopanel/v1/storage_pb';
	import { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';
	import { formatBytes } from '$lib/utils';
	import { formatDate } from '$lib/utils/time';
	import { uploadFile, cancelUpload, type UploadProgress } from '$lib/utils/chunked-upload';

	interface Props {
		server: Server;
		active?: boolean;
	}

	let { server, active = false }: Props = $props();

	let mods = $state<Mod[]>([]);
	let loading = $state(true);
	let uploading = $state(false);
	let uploadProgress = $state<UploadProgress | null>(null);
	let currentUploadFilename = $state('');
	let uploadAbortController = $state<AbortController | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);
	let deleteTarget = $state<Mod | null>(null);
	let deleteOpen = $state(false);
	let filterText = $state('');
	let dragActive = $state(false);
	let addDialogOpen = $state(false);
	let checkingUpdates = $state(false);
	let applyingUpdates = $state(false);
	let updatingFileNames = $state<string[]>([]);
	let chooseProviderOpen = $state(false);
	let chooseProviderFile = $state<string | null>(null);
	let chooseProviderAll = $state(false);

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
			loading = true;
			uploading = false;
			filterText = '';
			hasLoaded = false;
			updateCount = 0;
			updateOnly = false;
			providerOnly = false;
		}
	});

	$effect(() => {
		if (active && !hasLoaded) {
			hasLoaded = true;
			loadMods();
		}
	});

	async function loadMods(preserveUpdates?: Map<string, NonNullable<Mod['update']>>) {
		try {
			loading = true;
			const response = await rpcClient.mod.listMods({ serverId: server.id });
			mods = response.mods.map((mod) => {
				const update = preserveUpdates?.get(mod.fileName);
				return update ? { ...mod, update } : mod;
			});
		} catch {
			if (canHaveMods()) {
				notify.error('Failed to load mods');
			}
		} finally {
			loading = false;
		}
	}

	// Total mod updates the last CheckModUpdates found. Drives the
	// sticky banner above the list so the user has a persistent
	// indicator even when scrolled past the rows.
	let updateCount = $state(0);
	let updateCheckAt = $state(0);
	// Smoothly count down as mods get updated. The tween reads the
	// current value off the store / page state, so applying one
	// update animates the badge from e.g. 5 to 4 instead of jumping.
	const tweenedUpdateCount = new Tween(0, { duration: 350 });
	$effect(() => {
		tweenedUpdateCount.set(updateCount);
	});
	let updateOnly = $state(false);
	let providerOnly = $state(false);

	async function checkForUpdates() {
		if (checkingUpdates) return;
		checkingUpdates = true;
		try {
			const resp = await rpcClient.mod.checkModUpdates({ serverId: server.id });
			const updatesByName = new Map(
				resp.mods.filter((m) => !!m.update).map((m) => [m.fileName, m.update!] as const)
			);
			updateCount = updatesByName.size;
			updateCheckAt = Date.now();
			if (updatesByName.size === 0) {
				notify.info('All mods are up to date');
			} else {
				notify.success(
					`${updatesByName.size} ${updatesByName.size === 1 ? 'update' : 'updates'} available`
				);
			}
			await loadMods(updatesByName);
		} catch (err) {
			notify.error('Update check failed');
			console.error(err);
		} finally {
			checkingUpdates = false;
		}
	}

	async function applyAllUpdates() {
		if (applyingUpdates) return;
		const names = mods
			.filter((m) => m.update && !m.update.ignored && m.update.latestVersionId !== m.sourceVersionId)
			.map((m) => m.fileName);
		if (names.length === 0) return;
		applyingUpdates = true;
		updatingFileNames = names;
		try {
			const resp = await rpcClient.mod.applyModUpdates({ serverId: server.id, fileNames: names });
			const failedNames = new Set(resp.failed);
			const retainedUpdates = new Map(
				mods.filter((m) => failedNames.has(m.fileName) && m.update).map((m) => [m.fileName, m.update!])
			);
			if (resp.failed.length === names.length) {
				notify.error('No mods were updated. Try again.');
			} else if (resp.failed.length > 0) {
				notify.info(`Updated ${names.length - resp.failed.length}; ${resp.failed.length} failed. Try again.`);
			} else {
				notify.success(`Updated ${names.length} ${names.length === 1 ? 'mod' : 'mods'}`);
			}
			await loadMods(retainedUpdates);
			updateCount = mods.filter(
				(m) => m.update && !m.update.ignored && m.update.latestVersionId !== m.sourceVersionId
			).length;
		} catch (err) {
			notify.error('Bulk update failed');
			console.error(err);
		} finally {
			applyingUpdates = false;
			updatingFileNames = [];
		}
	}

	async function applyOneUpdate(fileName: string) {
		if (applyingUpdates) return;
		applyingUpdates = true;
		updatingFileNames = [fileName];
		try {
			const resp = await rpcClient.mod.applyModUpdates({
				serverId: server.id,
				fileNames: [fileName]
			});
			if (resp.failed.includes(fileName)) {
				notify.error(`Could not update ${fileName}. Try again.`);
			} else {
				notify.success(`Updated ${fileName}`);
			}
			const failed = resp.failed.includes(fileName);
			const retainedUpdates = new Map(
				mods
					.filter(
						(m) =>
							m.update &&
							(m.fileName !== fileName || failed) &&
							!m.update.ignored &&
							m.update.latestVersionId !== m.sourceVersionId
					)
					.map((m) => [m.fileName, m.update!] as const)
			);
			await loadMods(retainedUpdates);
			updateCount = mods.filter(
				(m) => m.update && !m.update.ignored && m.update.latestVersionId !== m.sourceVersionId
			).length;
		} catch (err) {
			notify.error('Update failed');
			console.error(err);
		} finally {
			applyingUpdates = false;
			updatingFileNames = [];
		}
	}

	function isApplyingMod(fileName: string): boolean {
		return updatingFileNames.includes(fileName);
	}

	async function dismissOneUpdate(fileName: string) {
		try {
			await rpcClient.mod.dismissModUpdate({
				serverId: server.id,
				fileName,
				restore: false
			});
			const retainedUpdates = new Map(
				mods
					.filter((m) => m.fileName !== fileName && m.update)
					.map((m) => [m.fileName, m.update!] as const)
			);
			await loadMods(retainedUpdates);
			updateCount = mods.filter(
				(m) => m.update && !m.update.ignored && m.update.latestVersionId !== m.sourceVersionId
			).length;
		} catch (err) {
			notify.error('Could not dismiss update');
			console.error(err);
		}
	}

	function openChooseProvider(fileName: string | null) {
		chooseProviderFile = fileName;
		chooseProviderAll = fileName === null;
		chooseProviderOpen = true;
	}

	function buildChooseProviderList(): Mod[] {
		if (chooseProviderAll) {
			return mods.filter(
				(m) => m.modSource === ModSource.MANUAL || m.modSource === ModSource.UNSPECIFIED
			);
		}
		if (!chooseProviderFile) return [];
		return mods.filter((m) => m.fileName === chooseProviderFile);
	}

	// Per-row version picker state. We cache the version list per mod so
	// The mod whose version the user wants to change. The dialog reads it.
	let changeVersionMod = $state<Mod | null>(null);

	function modSourceToIndexer(source: ModSource): ModIndexer {
		switch (source) {
			case ModSource.MODRINTH:
				return ModIndexer.MODRINTH;
			case ModSource.CURSEFORGE:
				return ModIndexer.CURSEFORGE;
			default:
				return ModIndexer.UNSPECIFIED;
		}
	}

	function sourceLabel(source: ModSource): { text: string; tone: 'default' | 'secondary' | 'outline' } {
		switch (source) {
			case ModSource.MODRINTH:
				return { text: 'Modrinth', tone: 'default' };
			case ModSource.CURSEFORGE:
				return { text: 'CurseForge', tone: 'default' };
			case ModSource.MODPACK:
				return { text: 'Modpack', tone: 'secondary' };
			case ModSource.MANUAL:
				return { text: 'Needs provider', tone: 'outline' };
			case ModSource.UNSPECIFIED:
				return { text: 'Needs provider', tone: 'outline' };
			default:
				return { text: 'Unknown', tone: 'outline' };
		}
	}

	function projectUrlFor(mod: Mod): string {
		const id = mod.sourceProjectId;
		if (!id) return '';
		if (mod.modSource === ModSource.MODRINTH) {
			return `https://modrinth.com/mod/${mod.sourceSlug || id}`;
		}
		if (mod.modSource === ModSource.CURSEFORGE) {
			return `https://www.curseforge.com/minecraft/${mod.sourceSlug ? `mc-mods/${mod.sourceSlug}` : `mc-mods/${id}`}`;
		}
		return '';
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
			notify.success(`Uploaded ${files.length} ${files.length === 1 ? 'file' : 'files'}`, {
				description: superseded.length
					? `Disabled ${superseded.join(', ')} for the same mod`
					: undefined
			});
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
			notify.success(`Mod ${!mod.enabled ? 'enabled' : 'disabled'}`);
			await loadMods();
		} catch {
			notify.error('Failed to toggle mod');
		}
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
			notify.success('Mod deleted');
			await loadMods();
		} catch {
			notify.error('Failed to delete mod');
		}
	}

	async function downloadMod(mod: Mod) {
		try {
			const response = await rpcClient.file.getFile({
				serverId: server.id,
				path: `${getModsDirectory()}/${mod.fileName}`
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
	let enabledCount = $derived(mods.filter((m) => m.enabled).length);

	let visibleMods = $derived.by(() => {
		let list = mods;
		if (providerOnly) {
			list = list.filter(
				(m) => m.modSource === ModSource.MANUAL || m.modSource === ModSource.UNSPECIFIED
			);
		}
		if (updateOnly) {
			list = list.filter(
				(m) =>
					!!m.update &&
					!m.update.ignored &&
					m.update.latestVersionId !== m.sourceVersionId
			);
		}
		if (filterText.trim()) {
			const q = filterText.trim().toLowerCase();
			list = list.filter(
				(m) =>
					m.displayName.toLowerCase().includes(q) ||
					m.fileName.toLowerCase().includes(q) ||
					m.modId.toLowerCase().includes(q)
			);
		}
		return list;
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
		{#if updateCount > 0}
			<div
				class="flex shrink-0 items-center justify-between gap-3 border-b border-status-busy/30 bg-status-busy/5 px-4 py-2 text-sm"
			>
				<div class="flex min-w-0 items-center gap-2">
					<CircleArrowUp class="size-4 shrink-0 text-status-busy" />
					<span class="truncate font-medium">
						<span class="tabular-nums">
							{Math.round(tweenedUpdateCount.current)}
						</span>
						{updateCount === 1 ? 'mod update' : 'mod updates'} available
					</span>
					{#if updateOnly}
						<Badge variant="outline" class="text-[10px]">filtered</Badge>
					{/if}
				</div>
				<div class="flex shrink-0 items-center gap-2">
					{#if !updateOnly}
						<Button
							variant="ghost"
							size="sm"
							onclick={() => (updateOnly = true)}
						>
							Show only updates
						</Button>
					{:else}
						<Button
							variant="ghost"
							size="sm"
							onclick={() => (updateOnly = false)}
						>
							Show all
						</Button>
					{/if}
					<Button
						size="sm"
						disabled={applyingUpdates}
						onclick={applyAllUpdates}
					>
						{#if applyingUpdates}
							<Loader2 class="size-3 animate-spin" />
							Applying...
						{:else}
							<Download class="size-3" />
							Update all
						{/if}
					</Button>
					<Button
						variant="ghost"
						size="icon"
						class="size-7"
						title="Dismiss banner (per-row dismiss still works)"
						onclick={() => (updateCount = 0)}
					>
						<X class="size-3.5" />
					</Button>
				</div>
			</div>
		{/if}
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
					<Button
						onclick={() => (addDialogOpen = true)}
						disabled={uploading}
						size="sm"
						variant="default"
					>
						<Plus class="size-4" />
						Add mod
					</Button>
					<Button
						onclick={() => fileInput?.click()}
						disabled={uploading}
						size="sm"
						variant="outline"
					>
						{#if uploading}
							<Loader2 class="size-4 animate-spin" />
						{:else}
							<Upload class="size-4" />
						{/if}
						Upload
					</Button>
					{#if mods.length > 0}
						<Button
							onclick={checkForUpdates}
							disabled={checkingUpdates || applyingUpdates}
							size="sm"
							variant="outline"
							title="Query Modrinth and CurseForge for newer mod versions"
						>
							{#if checkingUpdates}
								<Loader2 class="size-4 animate-spin" />
							{:else}
								<RefreshCw class="size-4" />
							{/if}
							Check for updates
						</Button>
					{/if}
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
					description="Upload .jar or .zip files, or drag and drop them anywhere here."
				>
					<Button onclick={() => fileInput?.click()} disabled={uploading} size="sm">
						<Upload class="size-4" />
						Upload
					</Button>
				</EmptyState>
			</div>
		{:else}
			<div class="flex shrink-0 flex-wrap items-center gap-2 border-b px-4 py-2.5">
				{#if mods.length > 6}
					<div class="relative min-w-40 max-w-xs flex-1">
						<Search
							class="absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
						/>
						<Input
							placeholder="Filter {dirLabel.toLowerCase()}..."
							class="h-8 pl-8"
							bind:value={filterText}
						/>
					</div>
				{/if}
				<Button
					variant={providerOnly ? 'secondary' : 'outline'}
					size="sm"
					class="h-8"
					aria-pressed={providerOnly}
					onclick={() => (providerOnly = !providerOnly)}
				>
					{providerOnly ? 'All providers' : 'Needs provider'}
				</Button>
			</div>

			{#if visibleMods.length === 0}
				<p class="flex min-h-0 flex-1 items-center justify-center text-sm text-muted-foreground">
					{#if providerOnly && updateOnly}
						No mods match the selected filters
					{:else if providerOnly && filterText.trim()}
						No mods without a provider match "{filterText}"
					{:else if providerOnly}
						All mods have a provider
					{:else}
						No {dirLabel.toLowerCase()} match "{filterText}"
					{/if}
				</p>
			{:else}
				<div class="min-h-0 flex-1 overflow-y-auto">
					<div class="divide-y">
						{#each visibleMods as mod (mod.id)}
							{@const src = sourceLabel(mod.modSource)}
							{@const update = mod.update}
							{@const hasUpdate = !!update && !update.ignored && update.latestVersionId !== mod.sourceVersionId}
							{@const projUrl = projectUrlFor(mod)}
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
										{#if mod.version}
											{#if mod.sourceProjectId && mod.modSource !== ModSource.MANUAL && mod.modSource !== ModSource.UNSPECIFIED}
												<button
													type="button"
													class="inline-flex h-6 items-center gap-1 rounded border border-dashed px-2 text-xs transition-colors hover:bg-accent/40"
													title="Change version of {mod.displayName}"
													onclick={() => (changeVersionMod = mod)}
												>
													<History class="size-3" />
													<span>{mod.version}</span>
												</button>
											{:else}
												<Badge variant="secondary" class="text-xs">{mod.version}</Badge>
											{/if}
										{/if}
										{#if !mod.enabled}
											<Badge variant="outline" class="text-xs">Disabled</Badge>
										{/if}
										{#if mod.modSource === ModSource.UNSPECIFIED || mod.modSource === ModSource.MANUAL}
											<button
												type="button"
												class="inline-flex h-5 items-center rounded-md border px-2 text-[10px] font-medium transition-colors hover:bg-accent/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
												aria-label="Choose a provider for {mod.displayName}"
												onclick={() => openChooseProvider(mod.fileName)}
											>
												{src.text}
											</button>
										{:else}
											<Badge variant={src.tone} class="text-[10px]">{src.text}</Badge>
										{/if}
									</div>
									{#if hasUpdate && update}
										<div class="mt-1">
											<Button
												size="sm"
												variant="outline"
												class="h-7 min-w-0 max-w-full gap-1.5 rounded-full border-status-busy/40 bg-status-busy/5 px-2.5 text-xs text-foreground transition-colors hover:border-status-busy/70 hover:bg-status-busy/10"
												onclick={() => applyOneUpdate(mod.fileName)}
												disabled={applyingUpdates}
												aria-label="Update {mod.displayName} to {update.latestDisplayName || update.latestVersion || 'the latest version'}"
												title="Update to {update.latestDisplayName || update.latestVersion}"
											>
												{#if isApplyingMod(mod.fileName)}
													<Loader2 class="size-3 animate-spin" />
												{:else}
													<CircleArrowUp class="size-3 shrink-0 text-status-busy" />
												{/if}
												<span class="shrink-0 font-medium">Update</span>
												{#if update.latestVersion || update.latestDisplayName}
													<span class="max-w-[min(12rem,35vw)] truncate border-l border-current/15 pl-1.5 text-muted-foreground">
														{update.latestVersion || update.latestDisplayName}
													</span>
												{/if}
											</Button>
										</div>
									{/if}
									<div class="mt-0.5 flex flex-wrap items-center gap-x-3 text-xs text-muted-foreground">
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

								<div
									class="flex shrink-0 items-center gap-1 opacity-60 transition-opacity group-hover:opacity-100"
								>
									{#if hasUpdate && update}
										<Button
											size="icon"
											variant="ghost"
											class="size-8"
											onclick={() => dismissOneUpdate(mod.fileName)}
											title="Ignore this update"
										>
											<X class="size-4" />
										</Button>
									{/if}
									{#if projUrl}
										<a
											href={projUrl}
											target="_blank"
											rel="noopener noreferrer"
											class="inline-flex size-8 items-center justify-center rounded-md hover:bg-accent/40"
											title="Open project page"
										>
											<ExternalLink class="size-4 text-muted-foreground" />
										</a>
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

<AddModDialog
	open={addDialogOpen}
	{server}
	installedMods={mods}
	onClose={() => (addDialogOpen = false)}
	onInstalled={() => loadMods()}
/>

<ChooseProviderDialog
	open={chooseProviderOpen}
	{server}
	mods={buildChooseProviderList()}
	onClose={() => (chooseProviderOpen = false)}
	onAdopted={() => loadMods()}
/>

<ChangeVersionDialog
	open={changeVersionMod !== null}
	{server}
	mod={changeVersionMod}
	onClose={() => (changeVersionMod = null)}
	onChanged={() => loadMods()}
/>

<ModInstallToast onExpand={() => (addDialogOpen = true)} />
