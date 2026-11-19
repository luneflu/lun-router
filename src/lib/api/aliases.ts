import type { ModelAlias } from '$lib/types';

export async function fetchModelAliases(): Promise<ModelAlias[]> {
	const res = await fetch('/api/aliases');
	if (!res.ok) {
		throw new Error(`Failed to fetch aliases: ${res.statusText}`);
	}
	const data = await res.json();
	return data.aliases || [];
}

export async function saveModelAlias(payload: ModelAlias): Promise<ModelAlias> {
	const res = await fetch('/api/aliases', {
		method: 'PUT',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		const errData = await res.json().catch(() => ({}));
		throw new Error(errData.error || `Failed to save alias: ${res.statusText}`);
	}
	const data = await res.json();
	return data.alias;
}

export async function deleteModelAlias(alias: string): Promise<void> {
	const res = await fetch(`/api/aliases/${encodeURIComponent(alias)}`, { method: 'DELETE' });
	if (!res.ok) {
		const errData = await res.json().catch(() => ({}));
		throw new Error(errData.error || `Failed to delete alias: ${res.statusText}`);
	}
}

/** Model IDs advertised by the gateway, for the target picker. */
export async function fetchGatewayModelIds(): Promise<string[]> {
	const res = await fetch('/v1/models');
	if (!res.ok) {
		throw new Error(`Failed to fetch models: ${res.statusText}`);
	}
	const data = await res.json();
	return (data.data || []).map((m: { id: string }) => m.id);
}
