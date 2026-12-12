import { loadSeed } from '../seed.mjs';
import { createFixtureServer } from '../server.mjs';
import { writeCreditSeed } from './credit-seed.mjs';

// Fixture app over the credit-string library, for the Playwright credit spec.
const model = loadSeed(writeCreditSeed());
const app = createFixtureServer(model);
const port = Number(process.env.FIXTURE_PORT ?? 4311);
const host = process.env.FIXTURE_HOST ?? '127.0.0.1';
const address = await app.listen(port, host);
console.log(`credit fixture app listening on http://${host}:${address.port}`);
