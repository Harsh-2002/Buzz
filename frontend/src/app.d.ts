/// <reference types="@sveltejs/kit" />

declare global {
	/** The app version from package.json, injected at build time. */
	const __APP_VERSION__: string;

	namespace App {
		interface Platform {}
		interface Locals {}
		interface PageData {}
		interface PageState {}
		interface Error {}
	}
}

export {};
