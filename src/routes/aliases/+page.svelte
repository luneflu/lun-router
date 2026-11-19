<script lang="ts">
	import { onMount } from 'svelte';
	import * as Card from '$lib/components/ui/card';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Badge } from '$lib/components/ui/badge';
	import { toast } from '$lib/state/toast.svelte';
	import {
		fetchModelAliases,
		saveModelAlias,
		deleteModelAlias,
		fetchGatewayModelIds
	} from '$lib/api/aliases';
	import type { ModelAlias } from '$lib/types';
	import TagIcon from '@lucide/svelte/icons/tag';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';

	let aliases = $state<ModelAlias[]>([]);
	let modelIds = $state<string[]>([]);
	let loading = $state(false);
	let saving = $state(false);
	let deleting = $state<string | null>(null);

	let newAlias = $state('');
	let newTarget = $state('');
	let newDescription = $state('');

	async function load() {
		loading = true;
		try {
			const [list, ids] = await Promise.all([fetchModelAliases(), fetchGatewayModelIds()]);
			aliases = list;
			modelIds = ids;
		} catch (e: unknown) {
			toast.error('Load Failed', e instanceof Error ? e.message : 'Failed to load aliases');
		} finally {
			loading = false;
		}
	}

	async function handleSave() {
		const alias = newAlias.trim();
		const target = newTarget.trim();
		if (!alias || !target) {
			toast.error('Validation Error', 'Alias and target are required');
			return;
		}
		saving = true;
		try {
			await saveModelAlias({ alias, target, description: newDescription.trim() || undefined });
			toast.success('Mask Saved', `${alias} now routes to ${target}`);
			newAlias = '';
			newTarget = '';
			newDescription = '';
			await load();
		} catch (e: unknown) {
			toast.error('Save Failed', e instanceof Error ? e.message : 'Failed to save alias');
		} finally {
			saving = false;
		}
	}

	async function handleDelete(alias: string) {
		if (!confirm(`Delete mask "${alias}"?`)) return;
		deleting = alias;
		try {
			await deleteModelAlias(alias);
			aliases = aliases.filter((a) => a.alias !== alias);
			toast.success('Mask Deleted', alias);
		} catch (e: unknown) {
			toast.error('Delete Failed', e instanceof Error ? e.message : 'Failed to delete alias');
		} finally {
			deleting = null;
		}
	}

	onMount(load);
</script>

<div class="flex flex-col gap-6">
	<Card.Root class="overflow-hidden p-0">
		<div class="border-b border-border bg-muted/20 p-6 sm:p-8">
			<div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
				<div class="flex items-start gap-4">
					<div
						class="flex size-14 shrink-0 items-center justify-center rounded-2xl border border-primary/20 bg-primary/10 text-primary shadow-xs"
					>
						<TagIcon class="size-7" />
					</div>
					<div class="flex flex-col gap-1.5">
						<div class="flex flex-wrap items-center gap-2.5">
							<h2 class="text-xl font-bold tracking-tight text-foreground">Model Masks</h2>
							<Badge variant="outline" class="font-mono text-[10px]">{aliases.length}</Badge>
						</div>
						<p class="max-w-2xl text-xs leading-relaxed text-muted-foreground">
							Clients ask for one model name; the router dispatches to another. Useful when an
							extension only accepts Claude names but you want it running on a cheaper model.
						</p>
					</div>
				</div>
				<Button
					variant="outline"
					size="sm"
					class="gap-1.5 text-xs"
					onclick={load}
					disabled={loading}
				>
					<RefreshCwIcon class={`size-3.5 ${loading ? 'animate-spin' : ''}`} />
					<span>Refresh</span>
				</Button>
			</div>
		</div>

		<!-- Add mask form -->
		<div class="grid gap-3 border-b border-border p-4 sm:grid-cols-[1fr_1fr_1fr_auto] sm:p-5">
			<div class="flex flex-col gap-1">
				<label class="text-[11px] font-medium text-muted-foreground" for="alias">Mask name</label>
				<Input
					id="alias"
					bind:value={newAlias}
					placeholder="claude-sonnet-4-5"
					class="h-8 font-mono text-xs"
				/>
			</div>
			<div class="flex flex-col gap-1">
				<label class="text-[11px] font-medium text-muted-foreground" for="target">Routes to</label>
				<Input
					id="target"
					bind:value={newTarget}
					list="gateway-models"
					placeholder="nvidia/deepseek-ai/deepseek-v3.2"
					class="h-8 font-mono text-xs"
				/>
				<datalist id="gateway-models">
					{#each modelIds as id (id)}
						<option value={id}></option>
					{/each}
				</datalist>
			</div>
			<div class="flex flex-col gap-1">
				<label class="text-[11px] font-medium text-muted-foreground" for="description"
					>Note (optional)</label
				>
				<Input
					id="description"
					bind:value={newDescription}
					placeholder="cheap lane"
					class="h-8 text-xs"
				/>
			</div>
			<div class="flex items-end">
				<Button size="sm" class="h-8 gap-1.5 text-xs" onclick={handleSave} disabled={saving}>
					<PlusIcon class="size-3.5" />
					<span>{saving ? 'Saving...' : 'Add Mask'}</span>
				</Button>
			</div>
		</div>

		<!-- List -->
		<Card.Content class="p-0">
			{#if aliases.length === 0}
				<div class="p-8 text-center">
					<p class="text-xs font-medium text-foreground">No masks yet</p>
					<p class="mt-1 text-xs text-muted-foreground">
						Add one above; it appears in /v1/models so clients can pick it.
					</p>
				</div>
			{:else}
				<ul class="divide-y divide-border">
					{#each aliases as item (item.alias)}
						<li class="flex flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-5">
							<div class="flex min-w-0 flex-col gap-1">
								<div class="flex flex-wrap items-center gap-2">
									<span class="font-mono text-xs font-semibold text-foreground">{item.alias}</span>
									<span class="text-[11px] text-muted-foreground">routes to</span>
									<span class="font-mono text-xs text-primary">{item.target}</span>
								</div>
								{#if item.description}
									<span class="text-[11px] text-muted-foreground">{item.description}</span>
								{/if}
							</div>
							<Button
								variant="ghost"
								size="sm"
								class="h-7 gap-1.5 px-2 text-xs text-destructive hover:bg-destructive/10 hover:text-destructive"
								disabled={deleting === item.alias}
								onclick={() => handleDelete(item.alias)}
							>
								<Trash2Icon class="size-3" />
								<span>Delete</span>
							</Button>
						</li>
					{/each}
				</ul>
			{/if}
		</Card.Content>
	</Card.Root>
</div>
