const rawOrigin = process.env.MUSIC_E2E_ORIGIN?.trim();
export const composedOrigin = rawOrigin ? rawOrigin.replace(/\/+$/, '') : null;
export const isComposed = composedOrigin !== null;

export const e2eUsername =
	process.env.MUSIC_E2E_USERNAME ?? (isComposed ? 'Demo A' : 'demo-a');
export const e2ePassword =
	process.env.MUSIC_E2E_PASSWORD ?? (isComposed ? 'fixture-usr-a' : 'fixture');
export const e2eSecondUsername =
	process.env.MUSIC_E2E_SECOND_USERNAME ?? (isComposed ? 'Demo B' : 'demo-b');
export const e2eSecondPassword =
	process.env.MUSIC_E2E_SECOND_PASSWORD ?? (isComposed ? 'fixture-usr-b' : 'fixture');
