import { request } from '#lib/api/client.ts';

export const stationAvailability = $state({ enabled: false, public: false });

export async function loadStationAvailability(): Promise<void> {
	try {
		const result = await request<{ enabled: boolean; public: boolean }>('/radio/availability');
		stationAvailability.enabled = result.enabled === true;
		stationAvailability.public = result.public === true;
	} catch {
		// Older servers and offline sessions have no discoverable station.
	}
}
