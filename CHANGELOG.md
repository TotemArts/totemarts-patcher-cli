# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

## [1.2.0] - Unreleased

### Added

- On Windows, `grant-access` asks for administrator permission to give the user write access to
  a game folder. The launcher uses it to install games in places such as Program Files.
- The Windows executable has an icon, version details and a manifest that makes it run as a normal user.

### Fixed

- Releases report their own version. 1.1.0 called itself 1.0.0.

## [1.1.0] - 2026-12-22

### Added

- On Linux and macOS, installed executables (`.exe`, `.sh`) are marked executable,
  including ones installed by older versions.

### Changed

- Patches are applied by a built-in xdelta3 decoder instead of running an external xdelta3 binary.
  The old behaviour is available with `--legacy-xdelta`, `-X`/`--xdelta` is only used together with it.
- Applying a patch fails early if the output grows past the expected file size.
- Requires Go 1.26 to build.

## [1.0.0] - 2023-12-28

Bumping to proper release version.

### Changed

- Truncate downloaded file if checksums mismatch. This allows graceful recovery on a retry
  instead of having to restart the entire process.

## [0.0.1] - 2023-12-27

### Added

- A changelog.

### Changed

- Better release infrastructure on the road to making releases with GitHub actions.
