const SAMPLE_SIZE = 16;

export type CoverColor = [number, number, number];

export async function sampleCover(url: string): Promise<CoverColor | null> {
	try {
		const source = new URL(url);
		if (source.protocol !== 'blob:' || source.origin !== window.location.origin) return null;

		const image = new Image();
		image.src = url;
		await image.decode();

		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = SAMPLE_SIZE;
		const context = canvas.getContext('2d');
		if (!context) return null;

		const { naturalWidth, naturalHeight } = image;
		const side = Math.min(naturalWidth, naturalHeight);
		context.drawImage(
			image,
			(naturalWidth - side) / 2,
			(naturalHeight - side) / 2,
			side,
			side,
			0,
			0,
			SAMPLE_SIZE,
			SAMPLE_SIZE
		);

		const { data } = context.getImageData(0, 0, SAMPLE_SIZE, SAMPLE_SIZE);
		return averageColor(data);
	} catch {
		// Invalid, revoked, or unreadable covers can still use the plain theme.
		return null;
	}
}

function averageColor(data: Uint8ClampedArray): CoverColor | null {
	let red = 0;
	let green = 0;
	let blue = 0;
	let total = 0;
	for (let index = 0; index < data.length; index += 4) {
		const r = data[index];
		const g = data[index + 1];
		const b = data[index + 2];
		const alpha = data[index + 3] / 255;
		// Favor chromatic pixels so neutral borders don't wash out the cover's hue.
		const weight = alpha * (0.15 + (Math.max(r, g, b) - Math.min(r, g, b)) / 255);
		red += r * weight;
		green += g * weight;
		blue += b * weight;
		total += weight;
	}
	if (!total) return null;
	return [red / total, green / total, blue / total];
}

export function coverTint(sample: CoverColor, canvas: string, dark: boolean, amount: number): string {
	// Cap bright covers in dark mode without raising the brightness of black artwork.
	const scale = dark ? Math.min(1, 76 / Math.max(...sample)) : 1;
	const channels = sample.map((value, index) => {
		const base = Number.parseInt(canvas.slice(1 + index * 2, 3 + index * 2), 16);
		const pigment = dark ? value * scale : 110 + value * 0.55;
		return Math.round(base + (pigment - base) * amount).toString(16).padStart(2, '0');
	});
	return `#${channels.join('')}`;
}
