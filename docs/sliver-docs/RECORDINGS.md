# Terminal recording inventory

The three landing-page clips use Sliver v1.7.9, the latest release when recorded on 2026-12-16. Both site designs show the same files with titles only. Version and date captions remain on documentation pages, and the recording headers retain their provenance.

| Landing-page clip | Current recording | Source |
| --- | --- | --- |
| Operator console | `console-preview.cast` | Official macOS ARM64 release v1.7.9, with the original logo-and-prompt presentation |
| Getting Started | `install-1.cast` | README curl one-liner installing Linux ARM64 release v1.7.9 in a disposable Debian container |
| Compile from Source | `compile-from-source.cast` | Fresh public clone of v1.7.9, full asset downloads, and native macOS ARM64 build using Go 1.27.5 with empty build caches |

The console clip restores the original colored logo, server banner and idle prompt using the v1.7.9 release binary. It contains no entered commands and preserves the raw ANSI colors. It replaces the historical `intro.cast` on the landing page.

The installation clip runs the README's exact `curl https://sliver.sh/install|sudo bash` command, shows dependency installation and signed release downloads, then runs `sliver` and connects to the server.

The source-build clip shows three commands: `git clone --branch v1.7.9 --depth 1 https://github.com/BishopFox/sliver.git`, `cd sliver`, and `make`. It preserves all Go, Zig and Garble asset downloads for six platforms, including extraction, packing and signature verification, and both successful binary builds. The capture used a clean checkout with no generated assets and empty build caches. Separate verification confirmed the 19 generated asset files and release revision `6cf3ad78bdc6eed799186194e6f4e6fd662dcd8c` in both binaries; diagnostic commands and their output are omitted from playback.

The recordings preserve terminal colors, use synthetic accounts or redact personal paths and identifiers. Timing edits shorten waits and leave time to read results. The console and installation clips omit the update-reminder line. Each new file includes its source revision and editing notes in the header. The console binary's SHA-256 was checked against the release asset metadata.

## Original recordings

This table records the versions present before the refresh. The original files remain available in Git history. Only the three landing-page clips were refreshed in this pass. The other recordings retain their original version and date captions.

The site originally used 22 of these 23 files. Only `custom_c2profile.cast` was already unreferenced. Dates come from the recording headers. The server banners identify the Sliver version in 19 recordings. Four recordings lack a banner, so their Sliver version is unknown.

| Original recording | Recorded (UTC) | Sliver version |
| --- | --- | --- |
| `intro.cast` | 2023-12-15 | v1.5.41 |
| `install-1.cast` | 2023-12-17 | v1.5.41 |
| `service-status-1.cast` | 2023-12-17 | Unknown |
| `sliver-generate-1.cast` | 2023-12-17 | v1.5.41 |
| `sliver-generate-2.cast` | 2023-12-17 | v1.5.41 |
| `beacon_generation.cast` | 2024-05-01 | v1.5.39 |
| `beacon_interractive.cast` | 2024-05-01 | v1.5.39 |
| `beacon_tasks.cast` | 2024-05-01 | v1.5.39 |
| `execute.cast` | 2024-05-01 | v1.5.39 |
| `filesystem.cast` | 2024-05-01 | v1.5.39 |
| `first-implant.cast` | 2024-05-01 | v1.5.39 |
| `shell.cast` | 2024-05-01 | v1.5.39 |
| `startup.cast` | 2024-05-01 | v1.5.39 |
| `compile-from-source.cast` | 2024-05-02 | v1.5.39 |
| `create_profile.cast` | 2024-05-02 | v1.5.39 |
| `custom_c2profile.cast` | 2024-05-02 | v1.5.39 |
| `implant_curl.cast` | 2024-05-02 | Unknown |
| `implant_custom_c2profile.cast` | 2024-05-02 | v1.5.39 |
| `implant_debug_logs.cast` | 2024-05-02 | Unknown |
| `sliver-docker-production.cast` | 2024-05-02 | Unknown |
| `stage_compress_encrypt.cast` | 2024-05-02 | v1.5.39 |
| `stage_implant.cast` | 2024-05-02 | v1.5.39 |
| `tcppivot.cast` | 2025-04-11 | v1.5.39 |

The Docker recording shows Go 1.22.2. That identifies its Go toolchain only.
