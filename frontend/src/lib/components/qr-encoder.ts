/**
 * On-device QR encoding for Party invite links. The encoder package is
 * imported lazily, only when an invite sheet actually shows a code, so the
 * main bundle never carries it and nothing about the link leaves the device:
 * there is no image service, no canvas and no network request involved.
 *
 * Error correction level M, automatic version (the smallest QR that fits).
 * Invite URLs are ASCII, which the encoder's byte mode handles directly.
 */
export interface QrMatrix {
	/** Modules per side, without the quiet zone. */
	count: number;
	/** Dark module per row, top to bottom. */
	dark: boolean[][];
}

/** Quiet-zone width in modules on every side (the QR specification minimum). */
export const QR_QUIET_ZONE = 4;

/** The slice of the package factory used here (its types declare a CJS-style
 * export; the ESM build this import resolves to carries it as `default`). */
interface QrFactory {
	(typeNumber: number, errorCorrectionLevel: string): {
		addData(data: string, mode?: string): void;
		make(): void;
		getModuleCount(): number;
		isDark(row: number, col: number): boolean;
	};
}

let encoderPromise: Promise<{ default: QrFactory }> | undefined;

export async function encodeQr(value: string): Promise<QrMatrix> {
	encoderPromise ??= import('qrcode-generator') as Promise<{ default: QrFactory }>;
	const { default: qrcode } = await encoderPromise;
	const qr = qrcode(0, 'M');
	qr.addData(value, 'Byte');
	qr.make();
	const count = qr.getModuleCount();
	const dark: boolean[][] = [];
	for (let row = 0; row < count; row += 1) {
		const line: boolean[] = [];
		for (let col = 0; col < count; col += 1) line.push(qr.isDark(row, col));
		dark.push(line);
	}
	return { count, dark };
}

/**
 * The SVG path (and viewBox size) for a matrix: dark runs merged per row,
 * offset by the quiet zone, so a code renders as one crisp path.
 */
export function qrSvg(matrix: QrMatrix): { size: number; path: string } {
	const size = matrix.count + QR_QUIET_ZONE * 2;
	const parts: string[] = [];
	for (let row = 0; row < matrix.count; row += 1) {
		const y = row + QR_QUIET_ZONE;
		let run = 0;
		for (let col = 0; col <= matrix.count; col += 1) {
			if (col < matrix.count && matrix.dark[row][col]) {
				run += 1;
			} else if (run > 0) {
				const x = col - run + QR_QUIET_ZONE;
				parts.push(`M${x} ${y}h${run}v1h-${run}Z`);
				run = 0;
			}
		}
	}
	return { size, path: parts.join('') };
}
