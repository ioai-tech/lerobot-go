# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.2.7] - 2026-12-18

### Fixed

- `SafeConcat` stream-copy path now rewrites packet PTS/DTS/duration in exact `1/(fps*512)` ticks via `-bsf:v setts=time_base=1/<fps*512>:ts=N*512:duration=512` and falls back to CFR re-encode for B-frame/edit-list inputs, preventing FFmpeg concat demuxer microsecond rounding from introducing 1-tick `stts` deltas (`511`/`513`) that break TorchCodec approximate seeking in LeRobot training
- `ValidateMP4` now inspects MP4 `moov/mdhd/stts` atoms to enforce uniform `timescale/fps` sample deltas and exact `mdhd` duration (`avg_frame_rate == fps/1`)

### Changed

- Requires Go 1.26.12 and bumps `golang.org/x/net`, `github.com/andybalholm/brotli`, and `github.com/klauspost/compress` for `govulncheck`

## [1.2.6] - 2026-10-22

### Added

- `StatsExternalVideo` stats mode: staging and `Merge` skip decoding episode MP4s for video feature stats and stop requiring video keys in their coverage checks, for callers that compute video stats themselves (each mode otherwise decodes every high-res episode video twice)

### Changed

- Requires Go 1.26.10 (stdlib, `x/net` and `grpc` security updates)

## [1.2.5] - 2026-09-04

### Changed

- `SafeConcat` stream-copies CFR episode MP4s (`-c copy`) and only re-encodes when copy fails `ValidateMP4`, so v3 merges of high-res multi-camera datasets skip a second libx264 pass
- `ValidateMP4` uses container packet counts and packet PTS instead of a full decode + `count_frames`

## [1.2.4] - 2026-08-16

### Fixed

- Keep image/video keys in `stats.json` when staging remuxed or external videos

## [1.2.3] - 2026-08-17

### Fixed

- v3.0 `SafeConcat` now uses the concat demuxer plus a single `setpts` re-encode, so large merges no longer open every episode MP4 in one `filter_complex` graph (OOM / `cfr concat failed: signal: killed`)
- Default worker count follows `GOMAXPROCS` (container CPU quota) instead of `NumCPU()-2`

## [Unreleased]

### Changed

- Rebranded to [IO-AI.TECH](https://io-ai.tech); official repository is [ioai-tech/lerobot-go](https://github.com/ioai-tech/lerobot-go)
- Module path: `github.com/ioai-tech/lerobot-go`; CLI binary renamed to `lerobot-go`

### Added

- GitHub Actions release workflow (GoReleaser on `v*` tags, multi-platform CLI archives)
- Bilingual README (English + 简体中文) with CLI and library quick starts
- `docs/CLI.md`, `docs/API.md`, and Chinese mirrors
- `examples/write_v30` and `examples/validate_dataset`
- CI workflow (test + golangci-lint), Makefile, GoReleaser config
- Public `StatsMode` and `FFmpegConfig` types for third-party API use
- MIT LICENSE

### Changed

- `create` CLI command documented as equivalent to API `Merge` (staging finalize)

## [0.2.0] - 2026-06-05

### Added

- LeRobot v2.1 and v3.0 writer with parallel staging and merge
- CLI: `validate`, `convert`, `create`, `merge`, `version`, `completion`
- v2.1-img support (image dtype embedded in parquet)
- Episode stats modes: `sampled` and `full`
- Video `features[].info` via ffprobe

[Unreleased]: https://github.com/ioai-tech/lerobot-go/compare/v1.2.7...HEAD
[1.2.7]: https://github.com/ioai-tech/lerobot-go/compare/v1.2.6...v1.2.7
[1.2.6]: https://github.com/ioai-tech/lerobot-go/compare/v1.2.5...v1.2.6
[1.2.5]: https://github.com/ioai-tech/lerobot-go/compare/v1.2.4...v1.2.5
[1.2.4]: https://github.com/ioai-tech/lerobot-go/compare/v1.2.3...v1.2.4
[1.2.3]: https://github.com/ioai-tech/lerobot-go/releases/tag/v1.2.3
[0.2.0]: https://github.com/ioai-tech/lerobot-go/releases/tag/v0.2.0
