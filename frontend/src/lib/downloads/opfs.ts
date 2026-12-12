const ROOT = 'music-downloads';

export function opfsSupported(): boolean {
	return (
		typeof navigator !== 'undefined' &&
		typeof navigator.storage?.getDirectory === 'function'
	);
}

export function safeAccountName(accountKey: string): string {
	return accountKey.replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 180) || 'account';
}

function splitPath(path: string): string[] {
	return path.split('/').filter(Boolean);
}

async function rootDirectory(): Promise<FileSystemDirectoryHandle> {
	const storage = navigator.storage;
	if (!storage?.getDirectory) throw new Error('Downloads are not supported in this browser.');
	const root = await storage.getDirectory();
	return root.getDirectoryHandle(ROOT, { create: true });
}

export async function accountDirectory(
	accountKey: string,
	create = true
): Promise<FileSystemDirectoryHandle> {
	const root = await rootDirectory();
	return root.getDirectoryHandle(safeAccountName(accountKey), { create });
}

async function directoryFor(
	accountKey: string,
	segments: string[],
	create: boolean
): Promise<FileSystemDirectoryHandle> {
	let directory = await accountDirectory(accountKey, create);
	for (const segment of segments) {
		directory = await directory.getDirectoryHandle(segment, { create });
	}
	return directory;
}

export async function getFileHandle(
	accountKey: string,
	path: string,
	create = false
): Promise<FileSystemFileHandle> {
	const parts = splitPath(path);
	const name = parts.pop();
	if (!name) throw new Error('Invalid download path.');
	const directory = await directoryFor(accountKey, parts, create);
	return directory.getFileHandle(name, { create });
}

export async function getDownloadFile(accountKey: string, path: string): Promise<File | null> {
	try {
		const handle = await getFileHandle(accountKey, path, false);
		return await handle.getFile();
	} catch {
		return null;
	}
}

export async function writeDownloadFile(
	accountKey: string,
	path: string,
	data: Blob | ArrayBuffer | ReadableStream<Uint8Array>
): Promise<number> {
	const handle = await getFileHandle(accountKey, path, true);
	const writable = await handle.createWritable();
	try {
		if (data instanceof ReadableStream) {
			await data.pipeTo(writable);
		} else {
			await writable.write(data);
			await writable.close();
		}
	} catch (error) {
		try {
			await writable.abort();
		} catch {
			// The stream may already be closed.
		}
		throw error;
	}
	const file = await handle.getFile();
	return file.size;
}

export async function truncateDownloadFile(
	accountKey: string,
	path: string,
	size: number
): Promise<void> {
	const handle = await getFileHandle(accountKey, path, true);
	const writable = await handle.createWritable({ keepExistingData: true });
	try {
		await writable.truncate(size);
		await writable.close();
	} catch (error) {
		try {
			await writable.abort();
		} catch {
			// The stream may already be closed.
		}
		throw error;
	}
}

export async function listDownloadFileNames(
	accountKey: string,
	directory: string
): Promise<string[]> {
	try {
		const dir = await directoryFor(accountKey, splitPath(directory), false);
		const names: string[] = [];
		for await (const [name, handle] of dir.entries()) {
			if (handle.kind === 'file') names.push(name);
		}
		return names;
	} catch {
		return [];
	}
}

export async function deleteDownloadFile(accountKey: string, path: string): Promise<void> {
	try {
		const parts = splitPath(path);
		const name = parts.pop();
		if (!name) return;
		const directory = await directoryFor(accountKey, parts, false);
		await directory.removeEntry(name);
	} catch {
		// Missing files are already removed.
	}
}

export async function deleteAccountDownloads(accountKey: string): Promise<void> {
	try {
		const root = await rootDirectory();
		await root.removeEntry(safeAccountName(accountKey), { recursive: true });
	} catch {
		// An absent account directory needs no cleanup.
	}
}

export function artFileName(albumId: string, version: string): string {
	return `${albumId}-${shortHash(version)}.img`;
}

export function shortHash(value: string): string {
	let hash = 2166136261;
	for (let index = 0; index < value.length; index += 1) {
		hash ^= value.charCodeAt(index);
		hash = Math.imul(hash, 16777619);
	}
	return (hash >>> 0).toString(16).padStart(8, '0');
}
