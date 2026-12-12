const DB_NAME = 'music-cache';
const DB_VERSION = 3;

let database: Promise<IDBDatabase> | null = null;

function open(): Promise<IDBDatabase> {
	if (typeof indexedDB === 'undefined') {
		return Promise.reject(new Error('IndexedDB is not available.'));
	}
	if (database) return database;
	database = new Promise((resolve, reject) => {
		const request = indexedDB.open(DB_NAME, DB_VERSION);
		request.onupgradeneeded = () => {
			const db = request.result;
			if (!db.objectStoreNames.contains('responses')) db.createObjectStore('responses');
			if (!db.objectStoreNames.contains('art')) db.createObjectStore('art');
			if (!db.objectStoreNames.contains('downloadJobs')) db.createObjectStore('downloadJobs');
			if (!db.objectStoreNames.contains('downloadManifests')) {
				db.createObjectStore('downloadManifests');
			}
			if (!db.objectStoreNames.contains('downloadTracks')) db.createObjectStore('downloadTracks');
			if (!db.objectStoreNames.contains('downloadArt')) db.createObjectStore('downloadArt');
			if (!db.objectStoreNames.contains('downloadParts')) db.createObjectStore('downloadParts');
		};
		request.onsuccess = () => resolve(request.result);
		request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
	});
	return database;
}

export async function idbGet<T>(store: string, key: string): Promise<T | undefined> {
	try {
		const db = await open();
		return await new Promise<T | undefined>((resolve, reject) => {
			const request = db.transaction(store, 'readonly').objectStore(store).get(key);
			request.onsuccess = () => resolve(request.result as T | undefined);
			request.onerror = () => reject(request.error);
		});
	} catch {
		return undefined;
	}
}

export async function idbGetAll<T>(store: string): Promise<T[]> {
	try {
		const db = await open();
		return await new Promise<T[]>((resolve, reject) => {
			const request = db.transaction(store, 'readonly').objectStore(store).getAll();
			request.onsuccess = () => resolve(request.result as T[]);
			request.onerror = () => reject(request.error);
		});
	} catch {
		return [];
	}
}

export async function idbSet(store: string, key: string, value: unknown): Promise<void> {
	try {
		const db = await open();
		await new Promise<void>((resolve, reject) => {
			const request = db.transaction(store, 'readwrite').objectStore(store).put(value, key);
			request.onsuccess = () => resolve();
			request.onerror = () => reject(request.error);
		});
	} catch {
		// Caching is an enhancement; quota or private-mode failure must not break the page.
	}
}

/** Journal writes must report failure so a download is never marked verified without them. */
export async function idbPut(store: string, key: string, value: unknown): Promise<void> {
	const db = await open();
	await new Promise<void>((resolve, reject) => {
		const transaction = db.transaction(store, 'readwrite');
		transaction.oncomplete = () => resolve();
		transaction.onerror = () =>
			reject(transaction.error ?? new Error('IndexedDB write failed.'));
		transaction.onabort = () =>
			reject(transaction.error ?? new Error('IndexedDB write was interrupted.'));
		transaction.objectStore(store).put(value, key);
	});
}

export async function idbDelete(store: string, key: string): Promise<void> {
	const db = await open();
	await new Promise<void>((resolve, reject) => {
		const request = db.transaction(store, 'readwrite').objectStore(store).delete(key);
		request.onsuccess = () => resolve();
		request.onerror = () => reject(request.error ?? new Error('IndexedDB delete failed.'));
	});
}

export async function idbDeletePrefix(store: string, prefix: string): Promise<void> {
	try {
		const db = await open();
		const keys = await new Promise<IDBValidKey[]>((resolve, reject) => {
			const request = db.transaction(store, 'readonly').objectStore(store).getAllKeys();
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error);
		});
		await new Promise<void>((resolve, reject) => {
			const transaction = db.transaction(store, 'readwrite');
			const objectStore = transaction.objectStore(store);
			for (const key of keys) {
				if (typeof key === 'string' && key.startsWith(prefix)) objectStore.delete(key);
			}
			transaction.oncomplete = () => resolve();
			transaction.onerror = () => reject(transaction.error);
		});
	} catch {
		// Ignore unavailable or blocked storage.
	}
}
