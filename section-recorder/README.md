# Section Recorder

A small Windows app that records a chosen section of an app window to MP4 or
AVI, with Start, Pause and Stop. Single exe, no installer.

## Build

From Linux or macOS with Go 1.24+ (and, for the icon and version info,
`apt install binutils-mingw-w64-x86-64`):

    ./build.sh

The version comes from `VERSION`; the exe lands in `dist/`.
`go test ./...` runs the platform-independent tests.

## Source history

The 1.6.0 source was rebuilt in December 2026 from the 1.6.0 exe (its function
map, text and log messages) plus earlier source files, after the original
working copy was lost. From then on the source lives in this repository.
