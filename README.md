# Sber Zvuk for cliamp

Standalone WebAssembly provider plugin for [Sber Zvuk](https://zvuk.com) (Сбер Звук) with [cliamp](https://github.com/bjarneo/cliamp). The repository includes `zvuk.wasm`.

You install plugins at your own risk. Review the source and permissions before you approve a plugin.

```sh
cliamp plugins install grold/cliamp-plugin-zvuk
cliamp setup zvuk
cliamp --provider zvuk
```

## Token setup

Sber Zvuk does not provide an OAuth app flow for third-party players, so the plugin uses your personal session token (`X-Auth-Token`):

1. Log in to your account at `https://zvuk.com` in your browser.
2. Open `https://zvuk.com/api/tiny/profile` in the same browser session.
3. Copy the string value of `"token"` from the JSON response.
4. Run `cliamp setup zvuk` (or select **Sber Zvuk** under **Provider Plugins** in `cliamp setup`) and paste the token.

## Features

- **Playlists & Personal Mixes**: Liked Tracks, **Сила Звука** (endless personal wave), **Плейлисты для вас** (For You mixes), My Playlists, and Saved Playlists.
- **Endless Wave**: When nothing follows the playing track in **Сила Звука** (including after shuffle), the plugin fetches the next wave batch and appends playable tracks to the queue.
- **Catalog Browsing**: Browse artists (`Artists`, `ArtistAlbums`), albums (`AlbumList` with `name` / `newest` sorting, `AlbumTracks`), and expandable albums in search results.
- **Search**: Search tracks and albums on Sber Zvuk.
- **Stream Resolution**: Resolves stream URLs lazily at playback time via Sber Zvuk GraphQL with configurable preferred quality (`flac`, `high`, `mid`) and automatic fallback (`flac -> high -> mid`, skipping DRM-only `flacdrm`).
- **Lyrics**: Fetches synchronized LRC or plain-text track lyrics.
- **Favorites Sync**: Like and unlike tracks directly from cliamp.

## Configuration

Open `cliamp setup` and select **Sber Zvuk** under **Provider Plugins**. Press `Ctrl+S` to save. Press `p` to open the provider or `d` to make it your startup source.

Ordinary settings live under `[plugins.zvuk]` in `config.toml`; secret tokens live in the plugin credential store. Restart cliamp after setup.

| Key | Storage | Default | Description |
|---|---|---|---|
| `token` | Credential store | — | Sber Zvuk session token (`X-Auth-Token`) |
| `quality` | `config.toml` | `flac` | Preferred quality (`flac`, `high`, `mid`) with fallback |

The module requests these permissions: `provider`, `http`, `credentials`, `control`. Inspect `plugin.json` for all features.

## Build and test

Use Go 1.26+ and the `cliamp` CLI.

```sh
make check
cliamp plugins install ./zvuk.wasm
```

All unit tests use local HTTP fixtures and require no personal Zvuk account.

## License

MIT. See [LICENSE](LICENSE).
