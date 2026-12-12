<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Select, SelectContent, SelectItem, SelectTrigger } from '$lib/components/ui/select';
	import { Switch } from '$lib/components/ui/switch';
	import { Separator } from '$lib/components/ui/separator';
	import { Badge } from '$lib/components/ui/badge';
	import { rpcClient } from '$lib/api/rpc-client';
	import { create } from '@bufbuild/protobuf';
	import { toast } from 'svelte-sonner';
	import { Loader2, Save, AlertCircle } from '@lucide/svelte';
	import type { Server } from '$lib/proto/discopanel/v1/common_pb';
	import * as _ from 'lodash-es';
	import { ServerStatus, ModLoader } from '$lib/proto/discopanel/v1/common_pb';
	import type { UpdateServerRequest } from '$lib/proto/discopanel/v1/server_pb';
	import { UpdateServerRequestSchema } from '$lib/proto/discopanel/v1/server_pb';
	import type { IndexedModpack, Version } from '$lib/proto/discopanel/v1/modpack_pb';
	import type {
		GetMinecraftVersionsResponse,
		GetModLoadersResponse,
		GetDockerImagesResponse
	} from '$lib/proto/discopanel/v1/minecraft_pb';
	import {
		GetMinecraftVersionsRequestSchema,
		GetModLoadersRequestSchema,
		GetDockerImagesRequestSchema
	} from '$lib/proto/discopanel/v1/minecraft_pb';
	import { Alert, AlertDescription } from '$lib/components/ui/alert';
	import AdditionalPortsEditor from '$lib/components/additional-ports-editor.svelte';
	import { getUniqueDockerImages } from '$lib/utils';
	import DockerOverridesEditor from '$lib/components/docker-overrides-editor.svelte';
	import { enumToString } from '$lib/utils';

	interface Props {
		server: Server;
		onUpdate?: () => void;
	}

	let { server, onUpdate }: Props = $props();

	let saving = $state(false);

	function safeToString(data?: unknown): string | undefined {
		if (!data) return undefined;
		try {
			return JSON.stringify(data, (_, value) =>
				typeof value === 'bigint' ? value.toString() : value
			);
		} catch (e) {
			console.error('Failed to parse dockerOverrides:', e);
			return undefined;
		}
	}

	let formData = $state<UpdateServerRequest>(
		create(UpdateServerRequestSchema, {
			id: server.id,
			name: server.name,
			description: server.description || '',
			port: server.port,
			maxPlayers: server.maxPlayers,
			memory: server.memory,
			modLoader: enumToString(ModLoader, server.modLoader),
			mcVersion: server.mcVersion,
			dockerImage: server.dockerImage,
			detached: server.detached,
			autoStart: server.autoStart,
			tpsCommand: server.tpsCommand || '',
			modpackId: '', // Not used in this context
			modpackVersionId: '', // Not used in this context
			additionalPorts: server.additionalPorts || [],
			dockerOverrides: server.dockerOverrides
		})
	);

	// --- Modpack switcher state (Overview tab) ---
	// The server has no modpackId field; pack usage is only visible via
	// GetServerConfig (cfPageUrl / cfModpackZip / modrinthModpack).
	type ModpackSource = 'fuego' | 'modrinth' | 'manual' | null;

	let modpack = $state<IndexedModpack | null>(null);
	let modpackSource = $state<ModpackSource>(null);
	let modpackVersions = $state<Version[]>([]);
	let currentVersionId = $state(''); // Version.id, '' = latest (unpinned)
	let selectedVersionId = $state('');
	let storedVersionSuffix = $state(''); // raw pin suffix from server config
	let loadingModpack = $state(true);
	let modpackError = $state<string | null>(null);
	let forceSync = $state(false);

	let hasModpack = $derived(modpackSource !== null);
	let switchableModpack = $derived(
		hasModpack && modpack !== null && modpackSource !== 'manual'
	);
	let modpackVersionDirty = $derived(
		switchableModpack && selectedVersionId !== currentVersionId
	);
	let forceSyncDirty = $derived(
		hasModpack && modpackSource !== 'manual' && modpack !== null && forceSync
	);

	let currentVersion = $derived(
		currentVersionId ? modpackVersions.find((v) => v.id === currentVersionId) : undefined
	);
	let selectedVersion = $derived(
		selectedVersionId ? modpackVersions.find((v) => v.id === selectedVersionId) : undefined
	);

	let isDirty = $derived(
		formData.name !== server.name ||
			formData.description !== (server.description || '') ||
			formData.port !== server.port ||
			formData.maxPlayers !== server.maxPlayers ||
			formData.memory !== server.memory ||
			(!hasModpack && formData.modLoader !== enumToString(ModLoader, server.modLoader)) ||
			(!hasModpack && formData.mcVersion !== server.mcVersion) ||
			formData.dockerImage !== server.dockerImage ||
			formData.detached !== server.detached ||
			formData.autoStart !== server.autoStart ||
			formData.tpsCommand !== (server.tpsCommand || '') ||
			safeToString(formData.additionalPorts) !== safeToString(server.additionalPorts || []) ||
			safeToString($state.snapshot(formData.dockerOverrides)) !==
				safeToString(server.dockerOverrides) ||
			modpackVersionDirty ||
			forceSyncDirty
	);

	// Available options
	let minecraftVersions = $state<GetMinecraftVersionsResponse | null>(null);
	let modLoaders = $state<GetModLoadersResponse | null>(null);
	let dockerImages = $state<GetDockerImagesResponse | null>(null);
	let loadingOptions = $state(true);

	// Reset state when server changes
	let previousServerId = $state(server.id);
	$effect(() => {
		if (server.id !== previousServerId) {
			previousServerId = server.id;

			// Reset form data to match new server
			formData = create(UpdateServerRequestSchema, {
				id: server.id,
				name: server.name,
				description: server.description || '',
				port: server.port,
				maxPlayers: server.maxPlayers,
				memory: server.memory,
				modLoader: enumToString(ModLoader, server.modLoader),
				mcVersion: server.mcVersion,
				dockerImage: server.dockerImage,
				detached: server.detached,
				autoStart: server.autoStart,
				tpsCommand: server.tpsCommand || '',
				modpackId: '', // Not used in this context
				modpackVersionId: '', // Not used in this context
				additionalPorts: server.additionalPorts || [],
				dockerOverrides: server.dockerOverrides
			});
			saving = false;
			// Reload options for new server
			loadOptions();
			loadModpackState();
		}
	});

	// Load available options
	$effect(() => {
		loadOptions();
		loadModpackState();
	});

	async function loadOptions() {
		try {
			loadingOptions = true;
			const [versions, loaders, images] = await Promise.all([
				rpcClient.minecraft.getMinecraftVersions(create(GetMinecraftVersionsRequestSchema, {})),
				rpcClient.minecraft.getModLoaders(create(GetModLoadersRequestSchema, {})),
				rpcClient.minecraft.getDockerImages(create(GetDockerImagesRequestSchema, {}))
			]);

			minecraftVersions = versions;
			modLoaders = loaders;
			dockerImages = images;
		} catch (_e) {
			toast.error('Failed to load options');
		} finally {
			loadingOptions = false;
		}
	}

	function handleMemoryInput(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const value = Number(input.value);

		// Prevent negative values
		if (value < 0) {
			input.value = '512';
			formData.memory = 512;
		}
	}

	function handleMaxPlayersInput(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const value = Number(input.value);

		// Prevent negative values and zero
		if (value <= 0) {
			input.value = '1';
			formData.maxPlayers = 1;
		}
	}

	async function handleSave() {
		if (!isDirty) return;

		if (
			(modpackVersionDirty || forceSyncDirty) &&
			server.status !== ServerStatus.STOPPED
		) {
			toast.error('Stop the server before changing the modpack version');
			return;
		}

		saving = true;
		const versionChanged = modpackVersionDirty;
		const syncRequested = forceSyncDirty;
		try {
			if (modpackVersionDirty && modpack) {
				const selected = modpackVersions.find((v) => v.id === selectedVersionId);
				// Same mapping as server creation: Modrinth expects the
				// versionNumber, CurseForge (fuego) expects the file id.
				const versionToSend =
					modpackSource === 'modrinth' && selected?.versionNumber
						? selected.versionNumber
						: selectedVersionId;
				const request = create(UpdateServerRequestSchema, {
					...formData,
					modpackId: modpack.id,
					modpackVersionId: versionToSend
				});
				await rpcClient.server.updateServer(request);
				currentVersionId = selectedVersionId;
			} else {
				const request = create(UpdateServerRequestSchema, formData);
				await rpcClient.server.updateServer(request);
			}

			if (forceSyncDirty) {
				const key =
					modpackSource === 'modrinth' ? 'modrinthForceSynchronize' : 'cfForceSynchronize';
				// Second recreation on purpose: UpdateServer already recreated the
				// container with the new pin, this applies the force-sync flag.
				await rpcClient.config.updateServerConfig({
					serverId: server.id,
					updates: { [key]: 'true' }
				});
				forceSync = false;
			}

			toast.success(
				versionChanged || syncRequested
					? 'Modpack updated. Container was recreated — start the server to re-sync.'
					: 'Server settings updated. Restart the server to apply changes.'
			);
			onUpdate?.();
		} catch (_e) {
			toast.error('Failed to update server settings');
		} finally {
			saving = false;
		}
	}

	function resetModpackState() {
		modpack = null;
		modpackSource = null;
		modpackVersions = [];
		currentVersionId = '';
		selectedVersionId = '';
		storedVersionSuffix = '';
		modpackError = null;
		forceSync = false;
	}

	async function loadModpackState() {
		const serverId = server.id;
		resetModpackState();
		loadingModpack = true;
		try {
			const response = await rpcClient.config.getServerConfig({ serverId });
			if (server.id !== serverId) return;
			const props = new Map(
				response.categories.flatMap((c) => c.properties).map((p) => [p.key, p.value])
			);
			const cfPageUrl = props.get('cfPageUrl') || '';
			const cfModpackZip = props.get('cfModpackZip') || '';
			const modrinthModpack = props.get('modrinthModpack') || '';

			if (cfModpackZip) {
				modpackSource = 'manual';
			} else if (cfPageUrl) {
				modpackSource = 'fuego';
				const marker = '/files/';
				const idx = cfPageUrl.lastIndexOf(marker);
				const baseUrl = idx > 0 ? cfPageUrl.slice(0, idx) : cfPageUrl;
				storedVersionSuffix = idx > 0 ? cfPageUrl.slice(idx + marker.length) : '';
				try {
					const result = await rpcClient.modpack.getModpackByURL({ url: baseUrl });
					if (server.id !== serverId) return;
					modpack = result.modpack ?? null;
				} catch (e) {
					console.error('Failed to resolve modpack by URL:', e);
				}
				if (!modpack) {
					modpackError = `Modpack page URL is set, but the pack was not found in the index.`;
				}
			} else if (modrinthModpack) {
				modpackSource = 'modrinth';
				const sep = modrinthModpack.indexOf(':');
				const spec = sep >= 0 ? modrinthModpack.slice(0, sep) : modrinthModpack;
				storedVersionSuffix = sep >= 0 ? modrinthModpack.slice(sep + 1) : '';
				try {
					const result = await rpcClient.modpack.searchModpacks({
						query: spec,
						indexer: 'modrinth',
						page: 1,
						pageSize: 10
					});
					if (server.id !== serverId) return;
					modpack =
						result.modpacks.find((m) => m.indexerId === spec) ?? result.modpacks[0] ?? null;
					if (!modpack) {
						const byId = await rpcClient.modpack.getModpack({ id: spec });
						if (server.id !== serverId) return;
						modpack = byId.modpack ?? null;
					}
				} catch (e) {
					console.error('Failed to resolve modrinth modpack:', e);
				}
				if (!modpack) {
					modpackError = `Modrinth pack "${modrinthModpack}" is set, but the pack was not found in the index.`;
				}
			} else {
				return;
			}

			if (modpack && modpackSource !== 'manual') {
				try {
					const versions = await rpcClient.modpack.getModpackVersions({ id: modpack.id });
					if (server.id !== serverId) return;
					modpackVersions = versions.versions || [];
				} catch (e) {
					console.error('Failed to load modpack versions:', e);
					modpackError =
						'Could not load pack versions (CurseForge needs an API key in global settings).';
					return;
				}
				if (!storedVersionSuffix || storedVersionSuffix === 'latest') {
					currentVersionId = '';
				} else {
					const match = modpackVersions.find(
						(v) => v.id === storedVersionSuffix || v.versionNumber === storedVersionSuffix
					);
					currentVersionId = match ? match.id : storedVersionSuffix;
				}
				selectedVersionId = currentVersionId;
			}
		} catch (e) {
			console.error('Failed to load modpack state:', e);
			modpackError = 'Failed to load modpack state from server config.';
		} finally {
			if (server.id === serverId) loadingModpack = false;
		}
	}

	function getCompatibleModLoaders(_mcVersion: string) {
		// The proto doesn't include version compatibility info, so all loaders are shown
		// Backend has SupportedVersions field but it's not populated or sent via proto
		return modLoaders?.modloaders || [];
	}
</script>

<div class="h-full space-y-6 overflow-y-auto p-4">
	{#if server.status !== ServerStatus.STOPPED}
		<Alert class="border-warning/50 bg-warning/10">
			<AlertCircle class="text-warning h-4 w-4" />
			<AlertDescription class="text-sm">
				Server must be stopped to modify these settings. Changes will take effect after restart.
			</AlertDescription>
		</Alert>
	{/if}

	<div class="grid gap-6 md:grid-cols-2">
		{#if loadingModpack}
			<div class="flex items-center gap-2 text-sm text-muted-foreground md:col-span-2">
				<Loader2 class="h-4 w-4 animate-spin" />
				Checking modpack configuration...
			</div>
		{:else if hasModpack}
			<div class="space-y-2 md:col-span-2">
				<Label class="text-sm font-medium">Modpack</Label>
				<div class="rounded-lg bg-muted/50 p-4">
					{#if modpackSource === 'manual'}
						<p class="text-sm">
							Custom uploaded modpack — version switching is not available.
						</p>
						<p class="mt-1 text-xs text-muted-foreground">
							Minecraft version and mod loader are managed by the uploaded pack.
						</p>
					{:else if modpack}
						<div class="flex items-start gap-3">
							{#if modpack.logoUrl}
								<img
									src={modpack.logoUrl}
									alt={modpack.name}
									class="h-12 w-12 rounded-md object-cover"
								/>
							{/if}
							<div class="min-w-0 flex-1">
								<div class="flex flex-wrap items-center gap-2">
									<h4 class="font-semibold">{modpack.name}</h4>
									<Badge variant="secondary" class="text-xs">{modpack.indexer}</Badge>
								</div>
								<p class="mt-0.5 text-xs text-muted-foreground">
									Currently: {currentVersion?.displayName ??
										(storedVersionSuffix || 'Latest version')}
								</p>
								<div class="mt-3">
									<Label for="modpack_version" class="text-xs font-medium text-muted-foreground">
										Pack version
									</Label>
									<Select
										type="single"
										value={selectedVersionId}
										onValueChange={(v) => (selectedVersionId = v || '')}
										disabled={saving || server.status !== ServerStatus.STOPPED}
									>
										<SelectTrigger id="modpack_version" class="mt-1 h-10 bg-background">
											<span class="text-sm">
												{selectedVersionId
													? (selectedVersion?.displayName ?? storedVersionSuffix)
													: 'Latest version'}
											</span>
										</SelectTrigger>
										<SelectContent>
											<SelectItem value="">Latest version</SelectItem>
											{#each modpackVersions as version (version.id)}
												<SelectItem value={version.id}>
													{version.displayName}
													{#if version.releaseType}
														<Badge
															variant={version.releaseType === 'release'
																? 'default'
																: version.releaseType === 'beta'
																	? 'secondary'
																	: 'outline'}
															class="ml-2 text-xs"
														>
															{version.releaseType}
														</Badge>
													{/if}
												</SelectItem>
											{/each}
										</SelectContent>
									</Select>
								</div>
								{#if modpackVersionDirty}
									<p class="mt-2 text-xs text-muted-foreground">
										Changing from {currentVersion?.displayName ??
											(storedVersionSuffix || 'latest')} to {selectedVersion?.displayName ??
											'latest'} recreates the container. Your added mods and configs are
										kept; removed pack files are re-synced on next start. A detailed
										per-file diff is not available yet.
									</p>
								{/if}
								<div
									class="mt-3 flex items-center justify-between rounded-lg bg-background/60 p-3"
								>
									<div class="space-y-0.5">
										<Label for="modpack_force_sync" class="cursor-pointer text-sm font-medium">
											Force re-synchronize
										</Label>
										<p class="text-xs text-muted-foreground">
											Re-evaluate excludes/includes on next start
										</p>
									</div>
									<Switch id="modpack_force_sync" bind:checked={forceSync} disabled={saving} />
								</div>
							</div>
						</div>
					{:else}
						<p class="text-sm">
							A modpack is configured for this server, but it was not found in the index.
						</p>
						{#if modpackError}
							<p class="mt-1 text-xs text-muted-foreground">{modpackError}</p>
						{/if}
						<p class="mt-1 text-xs text-muted-foreground">
							Change the pin manually in the Config tab (CurseForge / Modrinth).
						</p>
					{/if}
				</div>
				{#if modpackError && modpack}
					<p class="text-xs text-muted-foreground">{modpackError}</p>
				{/if}
			</div>
		{/if}

		<div class="space-y-2">
			<Label for="name" class="text-sm font-medium">Server Name</Label>
			<Input id="name" bind:value={formData.name} placeholder="My Server" class="h-10" />
		</div>

		<div class="space-y-2">
			<Label for="description" class="text-sm font-medium">Description</Label>
			<Input
				id="description"
				bind:value={formData.description}
				placeholder="A Minecraft server"
				class="h-10"
			/>
		</div>

		<div class="space-y-2">
			<Label for="port" class="text-sm font-medium">Port</Label>
			<Input
				id="port"
				type="number"
				bind:value={formData.port}
				min="1"
				max="65535"
				disabled={server.proxyHostname !== ''}
				class="h-10"
			/>
			{#if server.proxyHostname}
				<p class="text-xs text-muted-foreground">
					Port cannot be changed for proxy-enabled servers
				</p>
			{/if}
		</div>

		<div class="space-y-2">
			<Label for="memory" class="text-sm font-medium">Memory (MB)</Label>
			<Input
				id="memory"
				type="number"
				bind:value={formData.memory}
				oninput={handleMemoryInput}
				min="512"
				class="h-10"
			/>
			<p class="text-xs text-muted-foreground">
				Recommended: {formData.modLoader === 'vanilla' ? '2048' : '4096'} MB
			</p>
		</div>

		<div class="space-y-2">
			<Label for="max_players" class="text-sm font-medium">Max Players</Label>
			<Input
				id="max_players"
				type="number"
				bind:value={formData.maxPlayers}
				oninput={handleMaxPlayersInput}
				min="1"
				max="1000"
				class="h-10"
			/>
		</div>

		<div class="space-y-2">
			<Label for="mc_version" class="text-sm font-medium">Minecraft Version</Label>
			<Select
				type="single"
				disabled={loadingOptions || loadingModpack || server.status !== ServerStatus.STOPPED || hasModpack}
				value={formData.mcVersion}
				onValueChange={(value: string | undefined) => (formData.mcVersion = value || '')}
			>
				<SelectTrigger id="mc_version" class="h-10">
					<span>{formData.mcVersion || 'Select a version'}</span>
				</SelectTrigger>
				<SelectContent>
					{#if minecraftVersions}
						{#each minecraftVersions.versions as version (version.id)}
							<SelectItem value={version.id}>{version.id}</SelectItem>
						{/each}
					{/if}
				</SelectContent>
			</Select>
			{#if hasModpack}
				<p class="text-xs text-muted-foreground">
					Managed by the modpack — change the pack version instead.
				</p>
			{/if}
		</div>

		<div class="space-y-2">
			<Label for="mod_loader" class="text-sm font-medium">Mod Loader</Label>
			<Select
				type="single"
				disabled={loadingOptions || loadingModpack || server.status !== ServerStatus.STOPPED || hasModpack}
				value={formData.modLoader}
				onValueChange={(value: string) => (formData.modLoader = value)}
			>
				<SelectTrigger id="mod_loader" class="h-10">
					<span
						>{modLoaders?.modloaders?.find((l) => l.name === formData.modLoader)?.displayName ||
							_.startCase(formData.modLoader) ||
							'Select a mod loader'}</span
					>
				</SelectTrigger>
				<SelectContent>
					{#if formData.mcVersion}
						{#each getCompatibleModLoaders(formData.mcVersion || '') as loader (loader.name)}
							<SelectItem value={loader.name}>
								{loader.displayName}
							</SelectItem>
						{/each}
					{/if}
				</SelectContent>
			</Select>
			{#if hasModpack}
				<p class="text-xs text-muted-foreground">
					Managed by the modpack — change the pack version instead.
				</p>
			{/if}
		</div>

		<div class="space-y-2">
			<Label for="docker_image" class="text-sm font-medium"
				>Docker Image <span class="text-xs text-muted-foreground">(Advanced)</span></Label
			>
			<Select
				type="single"
				disabled={loadingOptions || server.status !== ServerStatus.STOPPED}
				value={formData.dockerImage}
				onValueChange={(value: string | undefined) => (formData.dockerImage = value || '')}
			>
				<SelectTrigger id="docker_image" class="h-10">
					<span>{formData.dockerImage || 'Select Docker image'}</span>
				</SelectTrigger>
				<SelectContent>
					{#each getUniqueDockerImages(dockerImages?.images || []) as image (image.tag)}
						<SelectItem value={image.tag}>
							{image.displayName || image.tag}
						</SelectItem>
					{/each}
				</SelectContent>
			</Select>
		</div>

		<div class="space-y-2">
			<Label for="tps_command" class="text-sm font-medium"
				>TPS Command <span class="text-xs text-muted-foreground">(Optional)</span></Label
			>
			<Input
				id="tps_command"
				placeholder="Polling TPS command"
				bind:value={formData.tpsCommand}
				class="h-10"
			/>
			<p class="text-xs text-muted-foreground">
				Override the TPS monitoring command (empty to disable). Use " ?? " to specify fallback
				commands (e.g., "forge tps ?? neoforge tps ?? tps")
			</p>
		</div>

		<div class="space-y-4">
			<h4 class="text-sm font-semibold">Lifecycle Management</h4>

			<div class="flex items-center justify-between rounded-lg bg-muted/50 p-4">
				<div class="space-y-0.5">
					<Label for="detached" class="cursor-pointer text-sm font-medium">Detached Mode</Label>
					<p class="text-xs text-muted-foreground">
						Server continues running when DiscoPanel stops (not available for proxied servers)
					</p>
				</div>
				<Switch
					id="detached"
					checked={formData.detached}
					disabled={server.proxyHostname !== ''}
					onCheckedChange={(checked) => {
						if (checked && server.proxyHostname !== '') {
							toast.error('Cannot detach proxied servers');
							formData.detached = false;
							return;
						}
						formData.detached = checked;
						// If detaching, disable auto-start
						if (checked) {
							formData.autoStart = false;
						}
					}}
				/>
			</div>

			<div class="flex items-center justify-between rounded-lg bg-muted/50 p-4">
				<div class="space-y-0.5">
					<Label for="auto_start" class="cursor-pointer text-sm font-medium">Auto Start</Label>
					<p class="text-xs text-muted-foreground">
						Automatically start when DiscoPanel starts{formData.detached
							? ' (disabled for detached servers)'
							: ''}
					</p>
				</div>
				<Switch
					id="auto_start"
					checked={formData.autoStart}
					disabled={formData.detached}
					onCheckedChange={(checked) => {
						if (formData.detached) {
							toast.error('Cannot enable auto-start for detached servers');
							formData.autoStart = false;
							return;
						}
						formData.autoStart = checked;
					}}
				/>
			</div>
		</div>
	</div>

	<Separator class="my-4" />

	<div class="space-y-4">
		<AdditionalPortsEditor
			bind:ports={formData.additionalPorts}
			disabled={saving}
			onchange={(ports) => (formData.additionalPorts = ports)}
		/>

		<DockerOverridesEditor
			bind:overrides={formData.dockerOverrides}
			disabled={saving}
			onchange={(overrides) => (formData.dockerOverrides = overrides)}
		/>
	</div>

	<Separator class="my-4" />

	<div class="flex justify-end pt-2">
		<Button onclick={handleSave} disabled={!isDirty || saving} size="sm" class="min-w-[120px]">
			{#if saving}
				<Loader2 class="mr-2 h-4 w-4 animate-spin" />
			{:else}
				<Save class="mr-2 h-4 w-4" />
			{/if}
			Save Changes
		</Button>
	</div>
</div>
