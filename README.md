# Buzz

**Your Jellyfin library, on your wavelength.**

Buzz is a self-hosted music app for phones and desktops. Play your library,
pick up on another device, or tune into a live station and vote for what plays
next. One Go service ships the installable web app.

![Buzz Home with Continue listening, library shortcuts, and album artwork](docs/screenshots/home.jpg)

## What you can do

- **Your library:** Browse, search, build playlists, and save songs or albums
  for offline listening. Liked Songs syncs with Jellyfin.
- **Discover more:** Get related tracks and recommendations with a reason.
  Buzz ranks them locally, without a third-party recommendation service.
- **Play on:** Move music or Radio between signed-in devices without losing
  your place in the queue.
- **Listen together:** Start a Party with a shared queue, or tune into Radio
  and vote. A Jellyfin admin can make Radio public in Settings.
- **Single sign-on:** Link Pocket ID or another OIDC provider to your Jellyfin
  account from Settings; local password and Quick Connect stay available.

## Try it locally

```sh
git clone https://github.com/Harsh-2002/Buzz.git
cd Buzz
(cd frontend && npm ci)
make build
MUSIC_FIXTURES=1 MUSIC_FIXTURE_SEED="$PWD/fixtures/seed/library.json" \
  MUSIC_RADIO_ENABLED=1 MUSIC_DATA_DIR="$(mktemp -d)" ./backend/music
```

Open [localhost:8090](http://127.0.0.1:8090) and sign in as **Demo A** with
`fixture-usr-a`. This demo uses synthetic data and does not need Jellyfin.

To use your own library, follow the [self-hosting guide](docs/OPERATIONS.md)
for the container, HTTPS, persistent storage, and optional Radio setup.

## Screenshots

| Albums | Liked Songs |
| --- | --- |
| [![Album grid with artwork and quick-play controls](docs/screenshots/albums.jpg)](docs/screenshots/albums.jpg) | [![Liked Songs with favorite tracks and play and shuffle controls](docs/screenshots/liked-songs.jpg)](docs/screenshots/liked-songs.jpg) |

| Radio | Play on |
| --- | --- |
| [![Radio showing the current song, waveform, and voting queue](docs/screenshots/radio.jpg)](docs/screenshots/radio.jpg) | [![Play on device picker showing where Radio is playing](docs/screenshots/play-on.jpg)](docs/screenshots/play-on.jpg) |

## Project layout

| Path | Contents |
| --- | --- |
| `backend/` | Go service, Jellyfin integration, playback, and Radio |
| `frontend/` | Web app, player, offline storage, and browser tests |
| `fixtures/` | Synthetic library and HTTP fixtures |
| `docs/` | Guides, API contract, screenshots, and historical research |

Run `make test` for backend, fixture-contract, and frontend checks. See
[frontend development](frontend/README.md) for browser tests and
[verification limits](docs/ARCHITECTURE.md#verification-limits) for device coverage.

[Architecture](docs/ARCHITECTURE.md) · [API](docs/API.md) ·
[Operations](docs/OPERATIONS.md) · [Fixtures](docs/FIXTURES.md) ·
[Research](docs/research/)
