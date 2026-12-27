# Configuration

## Running the plugin

| Mode | How |
|---|---|
| **Standalone** | `meta-mangabaka --listen :8903 --api-key KEY` (or `PLUGIN_LISTEN`, `PLUGIN_API_KEY`). Run by hand with no flags, it listens on `:8903`. Add it to meta as a remote provider by URL and key |
| **Managed** | meta starts the binary itself; nothing to configure here |

`GET /healthz` answers without a key, for container health checks; `meta-mangabaka healthcheck [--url URL]` probes it and exits non-zero when it fails. See [running.md](running.md) for the container image.

## Settings

meta shows these as a form (the plugin publishes a JSON Schema) and sends them to the plugin. Every setting has a default.

| Setting | Default | What |
|---|---|---|
| `dump_variant` | `default` | `default` or `full`. The full dump adds every source site's raw response; meta doesn't need it and it is much larger |
| `download_dir` | `$MANGABAKA_DOWNLOAD_DIR`, else `<user cache dir>/meta-mangabaka` | Where the dump is downloaded and decompressed. Needs about 3.7 GB free ([dump.md](dump.md#disk-space)). A relative path is resolved against the plugin's working directory |
| `dump_url` | `https://api.mangabaka.org/v1/database` | The directory the dump files are published in. Change it only for a mirror |
| `api_url` | `https://api.mangabaka.org` | MangaBaka's API, for searches and single-series lookups ([lookup.md](lookup.md)) |
| `api_search_per_minute` | `30` | Searches a minute, at most MangaBaka's limit of 30. Lower it if other MangaBaka clients share your IP |
| `api_get_per_minute` | `180` | Other API requests a minute, at most MangaBaka's limit of 180 |
| `api_timeout_seconds` | `30` | How long to wait for one API response |
| `checkpoint_every` | `1000` | Records between checkpoints, where meta commits a sync's progress |
| `keep_downloads` | `false` | Keep the compressed dump after decompressing it |

## Environment

| Variable | What |
|---|---|
| `MANGABAKA_DOWNLOAD_DIR` | Default for `download_dir`. The container image sets it to `/data` |
| `PLUGIN_LISTEN` | Standalone address, e.g. `:8903` (the `--listen` flag wins). The container image sets `:8903` |
| `PLUGIN_API_KEY` | Key callers must send as `Authorization: Bearer <key>` in standalone mode (the `--api-key` flag wins) |
| `HTTPS_PROXY`, `NO_PROXY` | Standard proxy settings for downloads and API calls |

## Schedule

The plugin suggests running the dump sync daily at 03:00 (`0 3 * * *`). MangaBaka builds its dump at 00:00 UTC. meta decides the real schedule. A sync whose dump hasn't changed since the last run ends at once without downloading anything.

## Network profile

The plugin declares meta's `network_profile` common service. meta hands it the network profile in effect for the `mangabaka` provider (configured in meta's admin: proxy or VPN container, challenge solver, rate limit, user agent, headers, timeouts), and every dump download and API call follows it. Without a profile the plugin connects directly with its own user agent.

The plugin keeps the profile and its settings in memory, so a restarted plugin has neither until meta sends them again. Its `Health` answer carries an ID that changes with every start, and meta names that ID on its calls: a restarted plugin refuses them, without making any request, until meta has set it up again ([restarts and instances](https://github.com/panelarr/meta/blob/main/docs/protocol.md#restarts-and-instances)). meta does this by itself and repeats the refused call. Run one copy of the plugin per address.

The plugin's own limits for MangaBaka's API still apply inside any profile: a profile can make the plugin slower, never faster than MangaBaka allows.
