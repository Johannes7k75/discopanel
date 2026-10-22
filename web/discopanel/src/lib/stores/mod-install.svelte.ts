// Shared install state for the bulk-add flow. The store outlives the
// AddModDialog so:
//   - The ModInstallToast (page-level) keeps showing progress after
//     the dialog closes mid-install.
//   - The queue survives a minimize -> close -> reopen cycle.

import type { ModIndexer } from '$lib/proto/discopanel/v1/mod_pb';
import type { ReleaseType } from '$lib/proto/discopanel/v1/storage_pb';

export type ModInstallStatus = 'pending' | 'installing' | 'done' | 'failed';

export interface ModInstallItem {
	projectId: string;
	title: string;
	indexer: number;
	versionId: string;
	fileName?: string;
	status: ModInstallStatus;
}

// Full queue entry. The dialog mutates this list as the user picks
// mods and changes versions; the per-mod install progress is read off
// the matching ModInstallItem keyed by projectId.
export interface InstallQueueItem {
	indexer: ModIndexer;
	projectId: string;
	title: string;
	iconUrl: string;
	versionId: string;
	versionNumber: string;
	releaseType: ReleaseType;
	fileName: string;
	dependencies: string[];
}

class ModInstallStore {
	active = $state(false);
	items = $state<ModInstallItem[]>([]);
	done = $state(0);
	total = $state(0);
	failed = $state(0);
	queue = $state<InstallQueueItem[]>([]);

	// Queue mutations. Returns true on add so the caller can show a
	// "already in list" toast for duplicates.
	addToQueue(item: InstallQueueItem): boolean {
		if (this.queue.find((q) => q.projectId === item.projectId)) return false;
		this.queue = [...this.queue, item];
		return true;
	}

	removeFromQueue(projectId: string) {
		this.queue = this.queue.filter((q) => q.projectId !== projectId);
	}

	updateInQueue(projectId: string, patch: Partial<InstallQueueItem>) {
		this.queue = this.queue.map((q) => (q.projectId === projectId ? { ...q, ...patch } : q));
	}

	clearQueue() {
		this.queue = [];
	}

	start(items: Array<Omit<ModInstallItem, 'status'>>) {
		this.items = items.map((i) => ({ ...i, status: 'pending' }));
		this.done = 0;
		this.total = items.length;
		this.failed = 0;
		this.active = true;
	}

	setStatus(projectId: string, status: ModInstallStatus) {
		const i = this.items.findIndex((it) => it.projectId === projectId);
		if (i < 0) return;
		const prev = this.items[i].status;
		this.items[i] = { ...this.items[i], status };
		// Bump the bookkeeping counters only on the first transition
		// into a terminal state so retried updates don't double-count.
		if (prev !== 'done' && status === 'done') this.done++;
		if (prev !== 'failed' && status === 'failed') this.failed++;
	}

	finish() {
		this.active = false;
	}

	reset() {
		this.items = [];
		this.done = 0;
		this.total = 0;
		this.failed = 0;
		this.active = false;
	}

	statusFor(projectId: string): ModInstallStatus | undefined {
		return this.items.find((i) => i.projectId === projectId)?.status;
	}
}

export const modInstall = new ModInstallStore();
