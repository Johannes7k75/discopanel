<script lang="ts">
	import { untrack } from 'svelte';
	import { SvelteMap } from 'svelte/reactivity';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import { Progress } from '$lib/components/ui/progress';
	import { Alert, AlertDescription, AlertTitle } from '$lib/components/ui/alert';
	import { Dialog, DialogContent } from '$lib/components/ui/dialog';
	import { EmptyState } from '$lib/components/app';
	import { rpcClient, rpcErrorMessage, silentCallOptions } from '$lib/api/rpc-client';
	import { notify } from '$lib/stores/activity.svelte';
	import { formatBytes } from '$lib/utils';
	import { formatDate } from '$lib/utils/time';
	import type { Server } from '$lib/proto/discopanel/v1/storage_pb';
	import type {
		CheckModUpdatesResponse,
		ModUpdateCandidate
	} from '$lib/proto/discopanel/v1/mod_pb';
	import { providerLabel, releaseLabel, releaseToneClass, restartHint } from './mod-helpers';
	import {
		AlertCircle,
		ArrowRight,
		CheckCircle2,
		ExternalLink,
		Loader2,
		RefreshCw,
		ScanSearch,
		X,
		XCircle
	} from '@lucide/svelte';

	interface Props {
		open: boolean;
		server: Server;
		initialCheck?: CheckModUpdatesResponse | null;
		onUpdated: () => Promise<void> | void;
	}

	interface RowStatus {
		state: 'pending' | 'updating' | 'done' | 'error';
		error?: string;
	}

	let { open = $bindable(false), server, initialCheck = null, onUpdated }: Props = $props();

	let loading = $state(false);
	let identifying = $state(false);
	let updating = $state(false);
	let cancelRequested = $state(false);
	let includeUnstable = $state(false);

	let error = $state('');
	let updates = $state<ModUpdateCandidate[]>([]);
	let checkedCount = $state(0);
	let pinnedCount = $state(0);
	let unindexedCount = $state(0);
	let checkErrors = $state<string[]>([]);

	let selected = new SvelteMap<string, boolean>();
	let statuses = new SvelteMap<string, RowStatus>();
	let doneCount = $state(0);
	let totalCount = $state(0);
	let currentModName = $state('');

	let wasOpen = false;
	let checkSeq = 0;

	let checkedUpdates = $derived(updates.filter((u) => selected.get(u.modId) ?? true));
	let failedCount = $derived(
		checkedUpdates.filter((u) => statuses.get(u.modId)?.state === 'error').length
	);
	let allChecked = $derived(updates.length > 0 && checkedUpdates.length === updates.length);

	function applyCheckResult(res: CheckModUpdatesResponse) {
		updates = res.updates;
		checkedCount = res.checkedCount;
		pinnedCount = res.pinnedCount;
		unindexedCount = res.unindexedCount;
		checkErrors = res.errors;
		selected.clear();
		statuses.clear();
		doneCount = 0;
		totalCount = 0;
		for (const u of res.updates) {
			selected.set(u.modId, true);
			statuses.set(u.modId, { state: 'pending' });
		}
	}

	$effect(() => {
		if (open && !wasOpen) {
			wasOpen = true;
			untrack(() => {
				includeUnstable = false;
				error = '';
				if (initialCheck) {
					++checkSeq;
					loading = false;
					applyCheckResult(initialCheck);
				} else {
					void runCheck();
				}
			});
		} else if (!open && wasOpen) {
			wasOpen = false;
		}
	});

	async function runCheck() {
		const seq = ++checkSeq;
		loading = true;
		error = '';
		selected.clear();
		statuses.clear();
		doneCount = 0;
		totalCount = 0;
		try {
			const res = await rpcClient.mod.checkModUpdates(
				{ serverId: server.id, includeUnstable },
				silentCallOptions
			);
			if (seq !== checkSeq) return;
			applyCheckResult(res);
		} catch (err) {
			if (seq !== checkSeq) return;
			error = rpcErrorMessage(err, 'Failed to check for mod updates');
		} finally {
			if (seq === checkSeq) loading = false;
		}
	}

	async function identifyUnindexed() {
		identifying = true;
		try {
			const res = await rpcClient.mod.identifyMods({ serverId: server.id }, silentCallOptions);
			notify.success(
				`Identified ${res.identifiedCount} ${res.identifiedCount === 1 ? 'mod' : 'mods'}`,
				{
					description:
						res.unmatchedCount > 0 ? `${res.unmatchedCount} unmatched` : undefined
				}
			);
			await onUpdated();
			await runCheck();
		} catch (err) {
			notify.error(rpcErrorMessage(err, 'Failed to identify mods'));
		} finally {
			identifying = false;
		}
	}

	function toggleAll(next: boolean) {
		for (const u of updates) {
			selected.set(u.modId, next);
		}
	}

	async function applySelectedUpdates() {
		const queue = checkedUpdates.filter((u) => statuses.get(u.modId)?.state !== 'done');
		if (queue.length === 0) return;

		updating = true;
		cancelRequested = false;
		doneCount = 0;
		totalCount = queue.length;

		let updatedAny = false;
		let errCount = 0;

		for (const u of queue) {
			if (cancelRequested) break;
			currentModName = u.displayName;
			statuses.set(u.modId, { state: 'updating' });
			try {
				await rpcClient.mod.installCatalogMod(
					{
						serverId: server.id,
						provider: u.provider,
						projectId: u.projectId,
						versionId: u.targetVersionId,
						replaceModId: u.modId
					},
					silentCallOptions
				);
				statuses.set(u.modId, { state: 'done' });
				updatedAny = true;
			} catch (err) {
				statuses.set(u.modId, {
					state: 'error',
					error: rpcErrorMessage(err, 'Update failed')
				});
				errCount++;
			}
			doneCount++;
		}

		updating = false;
		currentModName = '';

		if (updatedAny) {
			await onUpdated();
		}

		if (errCount === 0 && !cancelRequested) {
			notify.success(`Updated ${queue.length} ${queue.length === 1 ? 'mod' : 'mods'}`, {
				description: restartHint(server)
			});
			open = false;
		} else if (errCount > 0) {
			notify.error(`${errCount} ${errCount === 1 ? 'mod' : 'mods'} failed to update`);
		} else if (cancelRequested) {
			notify.info('Remaining updates cancelled');
		}
	}

	function handleOpenChange(next: boolean) {
		if (!next && (updating || identifying)) return;
		open = next;
	}
</script>

<Dialog {open} onOpenChange={handleOpenChange}>
	<DialogContent
		showCloseButton={false}
		class="flex h-[82vh] max-h-[760px] w-full max-w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-3xl"
	>
		<header class="flex shrink-0 items-center justify-between gap-3 border-b bg-muted/30 px-4 py-3 sm:px-5">
			<div class="min-w-0">
				<h2 class="truncate text-base font-semibold">Update All Mods</h2>
				<p class="mt-0.5 text-xs text-muted-foreground">
					{#if loading}
						Checking indexed mods against Modrinth & CurseForge...
					{:else}
						Checked {checkedCount} · {updates.length}
						{updates.length === 1 ? 'update' : 'updates'} · {pinnedCount} pinned
					{/if}
				</p>
			</div>

			<div class="flex shrink-0 items-center gap-1.5">
				<Button
					size="sm"
					variant="ghost"
					class="h-8 px-2.5 text-xs"
					disabled={loading || updating || identifying}
					onclick={() => void runCheck()}
				>
					<RefreshCw class="size-3.5 {loading ? 'animate-spin' : ''}" />
					Recheck
				</Button>
				<Button
					size="icon"
					variant="ghost"
					class="size-8"
					disabled={updating || identifying}
					onclick={() => (open = false)}
					title="Close"
				>
					<X class="size-4" />
				</Button>
			</div>
		</header>

		<div class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b px-4 py-2 sm:px-5">
			<label class="flex cursor-pointer items-center gap-2 text-xs text-muted-foreground select-none">
				<Checkbox
					checked={allChecked}
					disabled={loading || updating || updates.length === 0}
					onCheckedChange={(checked) => toggleAll(Boolean(checked))}
				/>
				<span>Select all ({checkedUpdates.length}/{updates.length})</span>
			</label>

			<label class="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none">
				<Checkbox
					checked={includeUnstable}
					disabled={loading || updating}
					onCheckedChange={(checked) => {
						includeUnstable = Boolean(checked);
						void runCheck();
					}}
				/>
				<span>Include beta & alpha</span>
			</label>
		</div>

		{#if !loading && unindexedCount > 0}
			<div
				class="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b bg-muted/20 px-4 py-2.5 text-xs sm:px-5"
			>
				<span class="text-muted-foreground">
					<span class="font-medium text-foreground">{unindexedCount}</span>
					{unindexedCount === 1 ? 'mod has' : 'mods have'} no <code>.index</code> metadata and
					cannot be checked yet.
				</span>
				<Button
					size="sm"
					variant="outline"
					class="h-7 px-2.5 text-xs"
					disabled={identifying || updating}
					onclick={identifyUnindexed}
				>
					{#if identifying}
						<Loader2 class="size-3.5 animate-spin" />
					{:else}
						<ScanSearch class="size-3.5" />
					{/if}
					Identify Mods
				</Button>
			</div>
		{/if}

		{#if updating || doneCount > 0}
			<div class="shrink-0 border-b bg-muted/20 px-4 py-2.5 sm:px-5">
				<div class="mb-1.5 flex items-center justify-between text-xs">
					<span class="font-medium">
						{#if updating}
							Updating {doneCount + 1} of {totalCount}: {currentModName}
						{:else}
							Finished {doneCount} of {totalCount}
						{/if}
					</span>
					<span class="tabular text-muted-foreground">
						{totalCount > 0 ? Math.round((doneCount / totalCount) * 100) : 0}%
					</span>
				</div>
				<Progress value={totalCount > 0 ? (doneCount / totalCount) * 100 : 0} class="h-1.5" />
			</div>
		{/if}

		<div class="min-h-0 flex-1 overflow-y-auto">
			{#if loading}
				<div class="flex h-full items-center justify-center p-8 text-sm text-muted-foreground">
					<Loader2 class="mr-2 size-5 animate-spin" />
					Checking for updates...
				</div>
			{:else if error}
				<div class="p-5">
					<Alert variant="destructive">
						<AlertCircle class="size-4" />
						<AlertTitle>Update check failed</AlertTitle>
						<AlertDescription>{error}</AlertDescription>
					</Alert>
				</div>
			{:else}
				{#if checkErrors.length > 0}
					<div class="border-b p-4 sm:px-5">
						<Alert>
							<AlertCircle class="size-4" />
							<AlertTitle>Some mods could not be checked</AlertTitle>
							<AlertDescription>
								<ul class="mt-1 list-disc space-y-0.5 pl-4 text-xs">
									{#each checkErrors as msg (msg)}
										<li>{msg}</li>
									{/each}
								</ul>
							</AlertDescription>
						</Alert>
					</div>
				{/if}

				{#if updates.length === 0}
					<div class="flex h-full items-center justify-center p-6">
						<EmptyState
							icon={CheckCircle2}
							title="All checked mods are up to date"
							description={pinnedCount > 0
								? `${pinnedCount} pinned ${pinnedCount === 1 ? 'mod was' : 'mods were'} skipped.`
								: 'No newer compatible releases were found.'}
						/>
					</div>
				{:else}
					<div class="divide-y">
						{#each updates as u (u.modId)}
							{@const isChecked = selected.get(u.modId) ?? true}
							{@const st = statuses.get(u.modId)}
							<div class="px-4 py-3 sm:px-5 {isChecked ? '' : 'opacity-55'}">
								<div class="flex items-start gap-3">
									<Checkbox
										class="mt-1"
										checked={isChecked}
										disabled={updating}
										onCheckedChange={(val) => selected.set(u.modId, Boolean(val))}
									/>

									<div class="min-w-0 flex-1 space-y-1">
										<div class="flex flex-wrap items-center gap-1.5">
											<span class="text-sm font-medium">{u.displayName}</span>
											<Badge variant="secondary" class="text-[10px]">
												{providerLabel(u.provider)}
											</Badge>
											{#if !u.enabled}
												<Badge variant="outline" class="text-[10px]">Disabled</Badge>
											{/if}
											<Badge
												variant="outline"
												class="text-[10px] {releaseToneClass(u.targetReleaseType)}"
											>
												{releaseLabel(u.targetReleaseType)}
											</Badge>
										</div>

										<div class="flex flex-wrap items-center gap-1.5 text-xs">
											<span class="font-mono text-muted-foreground">
												{u.currentVersionNumber || u.fileName}
											</span>
											<ArrowRight class="size-3 text-muted-foreground" />
											<span class="font-mono font-medium text-foreground">
												{u.targetVersionNumber || u.targetVersionName}
											</span>
											<span class="tabular text-muted-foreground">
												· {formatBytes(Number(u.targetFileSize))}
											</span>
											{#if u.targetFileDate}
												<span class="text-muted-foreground">
													· {formatDate(u.targetFileDate)}
												</span>
											{/if}
										</div>

										{#if st?.state === 'error' && st.error}
											<p class="text-xs text-status-danger">{st.error}</p>
										{/if}
									</div>

									<div class="flex shrink-0 items-center gap-1">
										{#if u.websiteUrl}
											<Button
												size="icon"
												variant="ghost"
												class="size-7"
												href={u.websiteUrl}
												target="_blank"
												rel="noopener noreferrer"
												title="Open project page"
											>
												<ExternalLink class="size-3.5" />
											</Button>
										{/if}
										{#if st?.state === 'updating'}
											<Loader2 class="size-4 animate-spin text-primary" />
										{:else if st?.state === 'done'}
											<CheckCircle2 class="size-4 text-status-ok" />
										{:else if st?.state === 'error'}
											<XCircle class="size-4 text-status-danger" />
										{/if}
									</div>
								</div>

								{#if u.changelog}
									<details class="mt-2 pl-7 text-xs">
										<summary class="cursor-pointer text-muted-foreground hover:text-foreground">
											Changelog
										</summary>
										<pre
											class="mt-1 max-h-36 overflow-y-auto rounded bg-muted/50 p-2 font-sans text-xs whitespace-pre-wrap text-muted-foreground"
										>{u.changelog}</pre>
									</details>
								{/if}
							</div>
						{/each}
					</div>
				{/if}
			{/if}
		</div>

		<footer class="flex shrink-0 items-center justify-end gap-2 border-t bg-muted/20 px-4 py-3 sm:px-5">
			{#if updating}
				<Button
					size="sm"
					variant="outline"
					disabled={cancelRequested}
					onclick={() => (cancelRequested = true)}
				>
					{cancelRequested ? 'Stopping...' : 'Stop remaining'}
				</Button>
			{:else}
				<Button size="sm" variant="outline" onclick={() => (open = false)}>Close</Button>
			{/if}
			<Button
				size="sm"
				disabled={loading || updating || checkedUpdates.length === 0}
				onclick={applySelectedUpdates}
			>
				{#if updating}
					<Loader2 class="size-3.5 animate-spin" />
					Updating...
				{:else if failedCount > 0}
					Retry failed ({failedCount})
				{:else}
					Update Selected ({checkedUpdates.length})
				{/if}
			</Button>
		</footer>
	</DialogContent>
</Dialog>
