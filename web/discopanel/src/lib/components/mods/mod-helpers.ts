import {
	ModProvider,
	ReleaseType,
	ServerStatus,
	type Server
} from '$lib/proto/discopanel/v1/storage_pb';
import { TONE_BADGE } from '$lib/server-status';

export function providerLabel(provider: ModProvider): string {
	switch (provider) {
		case ModProvider.MODRINTH:
			return 'Modrinth';
		case ModProvider.CURSEFORGE:
			return 'CurseForge';
		default:
			return 'Unknown';
	}
}

export function releaseLabel(rt: ReleaseType): string {
	switch (rt) {
		case ReleaseType.BETA:
			return 'Beta';
		case ReleaseType.ALPHA:
			return 'Alpha';
		default:
			return 'Release';
	}
}

export function releaseToneClass(rt: ReleaseType): string {
	switch (rt) {
		case ReleaseType.BETA:
			return TONE_BADGE.warn;
		case ReleaseType.ALPHA:
			return TONE_BADGE.danger;
		default:
			return TONE_BADGE.ok;
	}
}

export function formatCompactCount(num: bigint | number): string {
	const n = typeof num === 'bigint' ? Number(num) : num;
	if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
	if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
	return n.toString();
}

export function restartHint(server: Server): string | undefined {
	if (server.status === ServerStatus.RUNNING || server.status === ServerStatus.UNHEALTHY) {
		return 'Restart the server to apply mod changes.';
	}
	return undefined;
}
