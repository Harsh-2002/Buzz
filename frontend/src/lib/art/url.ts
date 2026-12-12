/** Widths the server serves for `/api/v1/art/{id}`; anything else is a 400. */
export type ArtWidth = 160 | 320 | 640 | 1024;

export function albumArtUrl(albumId: string | null | undefined, width: ArtWidth): string | null {
	return albumId ? `/api/v1/art/${albumId}?w=${width}` : null;
}
