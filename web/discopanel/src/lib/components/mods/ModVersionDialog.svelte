<script lang="ts">
	import { untrack } from 'svelte';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
	import { Dialog, DialogContent } from '$lib/components/ui/dialog';
	import { EmptyState } from '$lib/components/app';
	import { rpcClient, rpcErrorMessage, silentCallOptions } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import { TONE_BADGE } from '$lib/server-status';
	import { formatBytes } from '$lib/utils';
	import { formatDate, timestampToDate } from '$lib/utils/time';
	import type { Server, Mod } from '$lib/proto/discopanel/v1/storage_pb';
	import type {
		CatalogModVersion,
		GetModCatalogContextResponse,
		ModUpdateCandidate
	} from '$lib/proto/discopanel/v1/mod_pb';
	import { providerLabel, releaseLabel, releaseToneClass, restartHint } from './mod-helpers';
	import {
		AlertCircle,
		ArrowDown,
		ArrowUp,
		Check,
		ExternalLink,
		Loader2,
		Package,
		X
	} from '@lucide/svelte';

	interface Props {
		open: boolean;
		server: Server;
		mod: Mod | null;
		catalogContext: GetModCatalogContextResponse | null;
		recommendedUpdate?: ModUpdateCandidate | null;
		onUpdated: () => Promise<void> | void;
	}

	let {
		open = $bindable(false),
		server,
		mod,
		catalogContext,
		recommendedUpdate = null,
		onUpdated
	}: Props = $props();

	let versions = $state<CatalogModVersion[]>([]);
	let loading = $state(false);
	let error = $state('');
	let includeAllVersions = $state(false);
	let selectedVersionId = $state('');
	let installing = $state(false);

	let wasOpen = false;
	let loadSeq = 0;

	let meta = $derived(mod?.indexMeta ?? null);
	let currentVersionId = $derived(meta?.versionId ?? '');
	let currentVersion = $derived(versions.find((v) => v.versionId === currentVersionId) ?? null);
	let currentFileDate = $derived(timestampToDate(currentVersion?.fileDate)?.getTime() ?? null);

	$effect(() => {
		if (open && !wasOpen) {
			wasOpen = true;
			untrack(() => {
				includeAllVersions = false;
				selectedVersionId = '';
				versions = [];
				error = '';
				void fetchVersions();
			});
		} else if (!open && wasOpen) {
			wasOpen = false;
		}
	});

	async function fetchVersions() {
		if (!mod || !meta) return;
		const seq = ++loadSeq;
		loading = true;
		error = '';
		try {
			const res = await rpcClient.mod.getCatalogModVersions(
				{
					serverId: server.id,
					provider: meta.provider,
					projectId: meta.projectId,
					gameVersion: catalogContext?.mcVersion || server.mcVersion || '',
					modLoader: catalogContext?.loaders?.[0] ?? '',
					includeAllVersions
				},
				silentCallOptions
			);
			if (seq !== loadSeq) return;
			versions = res.versions;
			if (!versions.some((v) => v.versionId === selectedVersionId)) {
				const recommendedId = recommendedUpdate?.targetVersionId ?? '';
				const hasRecommended =
					recommendedId !== '' && versions.some((v) => v.versionId === recommendedId);
				selectedVersionId =
					(hasRecommended ? recommendedId : '') ||
					currentVersionId ||
					versions[0]?.versionId ||
					'';
			}
		} catch (err) {
			if (seq !== loadSeq) return;
			error = rpcErrorMessage(err, 'Failed to load versions');
		} finally {
			if (seq === loadSeq) loading = false;
		}
	}

	function compareDirection(v: CatalogModVersion): 'current' | 'upgrade' | 'downgrade' | null {
		if (!currentVersionId) return null;
		if (v.versionId === currentVersionId) return 'current';
		if (currentFileDate === null) return null;
		const vDate = timestampToDate(v.fileDate)?.getTime() ?? null;
		if (vDate === null) return null;
		if (vDate > currentFileDate) return 'upgrade';
		if (vDate < currentFileDate) return 'downgrade';
		return null;
	}

	async function installSelected() {
		if (!mod || !meta || !selectedVersionId || selectedVersionId === currentVersionId) return;
		const target = versions.find((v) => v.versionId === selectedVersionId);
		installing = true;
		try {
			await rpcClient.mod.installCatalogMod(
				{
					serverId: server.id,
					provider: meta.provider,
					projectId: meta.projectId,
					versionId: selectedVersionId,
					replaceModId: mod.id
				},
				silentCallOptions
			);
			notify.success(
				`Switched ${mod.displayName} to ${target?.versionNumber || target?.name || 'selected version'}`,
				{ description: restartHint(server) }
			);
			await onUpdated();
			open = false;
		} catch (err) {
			notify.error(rpcErrorMessage(err, 'Failed to switch mod version'));
		} finally {
			installing = false;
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
		class="flex h-[80vh] max-h-[720px] w-full max-w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl"
	>
		<header class="flex shrink-0 items-center justify-between gap-3 border-b bg-muted/30 px-4 py-3 sm:px-5">
			<div class="min-w-0">
				<div class="flex flex-wrap items-center gap-2">
					<h2 class="truncate text-base font-semibold">
						Change Version · {mod?.displayName ?? 'Mod'}
					</h2>
					{#if meta}
						<Badge variant="secondary" class="text-[11px]">{providerLabel(meta.provider)}</Badge>
					{/if}
				</div>
				<p class="mt-0.5 truncate text-xs text-muted-foreground">
					{#if meta?.versionNumber}
						Installed: <span class="font-medium text-foreground">{meta.versionNumber}</span>
					{:else if mod?.fileName}
						Installed: <span class="font-mono">{mod.fileName}</span>
					{/if}
				</p>
			</div>

			<div class="flex shrink-0 items-center gap-1.5">
				{#if meta?.websiteUrl}
					<Button
						size="icon"
						variant="ghost"
						class="size-8"
						href={meta.websiteUrl}
						target="_blank"
						rel="noopener noreferrer"
						title="Open project page"
					>
						<ExternalLink class="size-4" />
					</Button>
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

		<div class="flex shrink-0 items-center justify-between gap-2 border-b px-4 py-2 sm:px-5">
			<span class="text-xs text-muted-foreground">
				{includeAllVersions
					? 'Showing all versions across Minecraft releases & loaders'
					: `Filtered for MC ${catalogContext?.mcVersion || server.mcVersion}${catalogContext?.loaders?.[0] ? ` · ${catalogContext.loaders[0]}` : ''}`}
			</span>
			<label class="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none">
				<Checkbox
					checked={includeAllVersions}
					disabled={loading || installing}
					onCheckedChange={(checked) => {
						includeAllVersions = Boolean(checked);
						void fetchVersions();
					}}
				/>
				<span>Show all MC versions & loaders</span>
			</label>
		</div>

		<div class="min-h-0 flex-1 overflow-y-auto">
			{#if loading}
				<div class="flex h-full items-center justify-center p-8 text-sm text-muted-foreground">
					<Loader2 class="mr-2 size-5 animate-spin" />
					Loading versions...
				</div>
			{:else if error}
				<div class="p-5">
					<Alert variant="destructive">
						<AlertCircle class="size-4" />
						<AlertTitle>Failed to load versions</AlertTitle>
						<AlertDescription>{error}</AlertDescription>
					</Alert>
				</div>
			{:else if versions.length === 0}
				<div class="flex h-full items-center justify-center p-6">
					<EmptyState
						icon={Package}
						title="No compatible versions found"
						description='Enable "Show all MC versions & loaders" above to see every version.'
					/>
				</div>
			{:else}
				<div class="divide-y">
					{#each versions as ver (ver.versionId)}
						{@const isSelected = selectedVersionId === ver.versionId}
						{@const isRecommended = recommendedUpdate?.targetVersionId === ver.versionId}
						{@const dir = compareDirection(ver)}
						<div
							class="px-4 py-2.5 transition-colors hover:bg-accent/35 sm:px-5 {isRecommended
								? 'border-l-2 border-l-status-warn bg-status-warn/10'
								: isSelected
									? 'bg-accent/55'
									: ''}"
						>
							<button
								type="button"
								class="flex w-full items-start gap-3 text-left"
								disabled={installing}
								onclick={() => (selectedVersionId = ver.versionId)}
							>
								<div
									class="mt-1 flex size-4 shrink-0 items-center justify-center rounded-full border {isSelected
										? 'border-primary bg-primary text-primary-foreground'
										: 'border-input'}"
								>
									{#if isSelected}
										<Check class="size-2.5" />
									{/if}
								</div>

								<div class="min-w-0 flex-1">
									<div class="flex flex-wrap items-center gap-1.5">
										<span class="text-sm font-medium">{ver.versionNumber || ver.name}</span>
										<Badge variant="outline" class="text-[10px] {releaseToneClass(ver.releaseType)}">
											{releaseLabel(ver.releaseType)}
										</Badge>
										{#if isRecommended}
											<Badge variant="outline" class="text-[10px] {TONE_BADGE.warn}">
												<ArrowUp class="size-2.5" />
												Update available
											</Badge>
										{/if}
										{#if dir === 'current'}
											<Badge variant="secondary" class="text-[10px]">Current</Badge>
										{:else if dir === 'upgrade' && !isRecommended}
											<Badge variant="outline" class="text-[10px] {TONE_BADGE.ok}">
												<ArrowUp class="size-2.5" />
												Upgrade
											</Badge>
										{:else if dir === 'downgrade'}
											<Badge variant="outline" class="text-[10px] {TONE_BADGE.busy}">
												<ArrowDown class="size-2.5" />
												Downgrade
											</Badge>
										{/if}
									</div>
									<div class="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
										<span class="truncate font-mono">{ver.fileName}</span>
										<span class="tabular shrink-0">{formatBytes(Number(ver.fileSize))}</span>
										{#if ver.fileDate}
											<span class="shrink-0">{formatDate(ver.fileDate)}</span>
										{/if}
									</div>
									{#if includeAllVersions && (ver.gameVersions.length > 0 || ver.loaders.length > 0)}
										<div class="mt-1 flex flex-wrap gap-1 text-[10px] text-muted-foreground">
											{#each ver.loaders as l (l)}
												<Badge variant="outline" class="px-1.5 py-0 text-[10px] capitalize">
													{l}
												</Badge>
											{/each}
											{#if ver.gameVersions.length > 0}
												<span>MC {ver.gameVersions.slice(0, 4).join(', ')}</span>
											{/if}
										</div>
									{/if}
								</div>
							</button>

							{#if ver.changelog}
								<details class="mt-1.5 pl-7 text-xs">
									<summary class="cursor-pointer text-muted-foreground hover:text-foreground">
										Changelog
									</summary>
									<pre
										class="mt-1 max-h-36 overflow-y-auto rounded bg-muted/50 p-2 font-sans text-xs whitespace-pre-wrap text-muted-foreground"
									>{ver.changelog}</pre>
								</details>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
		</div>

		<footer class="flex shrink-0 items-center justify-end gap-2 border-t bg-muted/20 px-4 py-3 sm:px-5">
			<Button size="sm" variant="outline" disabled={installing} onclick={() => (open = false)}>
				Cancel
			</Button>
			<Button
				size="sm"
				disabled={installing || loading || !selectedVersionId || selectedVersionId === currentVersionId}
				onclick={installSelected}
			>
				{#if installing}
					<Loader2 class="size-3.5 animate-spin" />
					Installing...
				{:else if recommendedUpdate && selectedVersionId === recommendedUpdate.targetVersionId}
					<ArrowUp class="size-3.5" />
					Update to {recommendedUpdate.targetVersionNumber || 'Latest'}
				{:else}
					Install Selected Version
				{/if}
			</Button>
		</footer>
	</DialogContent>
</Dialog>
