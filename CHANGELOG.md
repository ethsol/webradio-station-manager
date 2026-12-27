# Changelog

All notable changes to WebRadio Station Manager are documented in this file.

## [1.0.1] - 2026-12-27

- **Safe radio sync order:** Keep images referenced by the active `map.csv` protected during upload. Pre-delete only true orphans, commit new PNGs -> `map.csv` -> playlist, and remove obsolete PNGs only after commit. LittleFS capacity estimation now uses 4 KiB blocks, and editing sessions wait for playback to stop (`station_manager && !playing`) before writing.
- **Force full re-read:** Added an optional **Force re-read** (`force`) option for FusionBeat reads to bypass the local size/hash cache and detect same-size remote image changes.
- **Preserve 3-column `map.csv`:** Round-trip preserves source URLs (`name\turl\tfile`) and remote-only entries while respecting the firmware's 510-byte line limit.
- **Logo discovery & native WebP support:** Added TuneIn OPML search with alternate CDN URL fallbacks, percent-encoding for spaces in catalog URLs, and direct Go WebP decoding (`golang.org/x/image/webp`) for URL imports and batch jobs.
- **Clearer diagnostics:** Distinguishes upstream image host HTTP errors (e.g. 403) from radio rejections, reports final host after redirects, retries 403 once without `Referer`, and records per-candidate attempt details in batch jobs.
- **Flexible playlist import:** Supports `\t`, `;`, and `,` delimiters, skips optional header rows, preserves up to 10 extension columns, and tolerates non-`0/1` values in headerless column 3 with a warning.

*Thanks to Zsolt Simon for the compatibility review and FusionBeat Station Manager reference implementation.*

## [1.0.0] - 2026-12-26

- Initial release.
