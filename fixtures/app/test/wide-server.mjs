import { loadSeed } from '../seed.mjs';
import { createFixtureServer } from '../server.mjs';
import { writeWideSeed } from './wide-seed.mjs';

// Fixture app over the derived wide library, for the wide-shelf spec.
const model = loadSeed(writeWideSeed());
const app = createFixtureServer(model);
const port = Number(process.env.FIXTURE_PORT ?? 4831);
const host = process.env.FIXTURE_HOST ?? '127.0.0.1';
const address = await app.listen(port, host);
console.log(`wide fixture app listening on http://${host}:${address.port}`);
