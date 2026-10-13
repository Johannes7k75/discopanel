// Shared install state for the bulk-add flow. The store outlives the
// AddModDialog so the ModInstallToast can keep showing progress
// after the dialog closes (or is closed by the user) mid-install.

export type ModInstallStatus = 'pending' | 'installing' | 'done' | 'failed';

export interface ModInstallItem {
	projectId: string;
	title: string;
	indexer: number;
	versionId: string;
	status: ModInstallStatus;
}

class ModInstallStore {
	active = $state(false);
	items = $state<ModInstallItem[]>([]);
	done = $state(0);
	total = $state(0);
	failed = $state(0);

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
}

export const modInstall = new ModInstallStore();
