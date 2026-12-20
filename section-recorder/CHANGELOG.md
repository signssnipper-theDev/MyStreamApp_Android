# Section Recorder changelog

## 1.6.1
- **Better-looking recordings.**
  - MP4: Windows' software encoder now uses quality-based encoding, so the
    picture stays sharp when people move instead of turning blocky.
    Graphics card encoders use variable bitrate. Both use the H.264 High
    profile when the encoder allows it, and a key frame every 2 seconds.
  - MP4 bitrate doubled (about 0.3 bits per pixel, at least 4 Mbit/s, at most
    60 Mbit/s); small sections such as a MultiGridView tile benefit most.
  - AVI: JPEG quality raised from 85 to 93 (bigger files, fewer blotches).
  - MP4 through ffmpeg: CRF 19 instead of 23.
- The log now records the bitrate and which quality settings the encoder took.
- Tip: a recording is only as sharp as the section on screen. Make the window
  or tile bigger before recording, and prefer "keep at top-left" over "scale
  with window".

## 1.6.0
- **Record a MultiGridView feed with its own sound.** MultiGridView for Windows
  (1.14.0 / 2.1.1 and newer) has "Record this feed" in each tile's menu. It
  starts a recording here of just that tile, with that feed's sound, even while
  the tile is muted. Sound is 48 kHz stereo: AAC in MP4, PCM in AVI (added
  afterwards when ffmpeg makes the MP4).
- The link listens on this PC only (127.0.0.1) with a private key in
  `%APPDATA%\SectionRecorder\link.json`. MultiGridView starts Section Recorder
  if it isn't running.
- Linked recordings follow the tile when the grid is rearranged or resized, use
  this app's frame rate, format, folder, Google Drive and auto-save settings,
  and are named `Recording_<date>_<time>_<feed>.mp4`.
- The status line lists linked recordings; MultiGridView shows their time and
  warns when no sound is arriving.

## 1.5.2
- MP4 is written in playable chunks (fragmented MP4), so a file stays
  playable even if finishing it fails.
- The Windows software encoder is tried first; graphics card encoders after.
- Stop no longer gets stuck on "Saving...": after 20 seconds the app gives up
  on an encoder that stopped responding, and skips it from then on.
- Test MP4 gives up after 20 seconds too.

## 1.5.1
- Fixed MP4 recording failing on every PC with 0xC00D36FA (a wrong file type
  ID).

## 1.5.0
- Up to 8 sources, each with its own window, section and resize behaviour,
  each saved to its own file (`_S1`, `_S2`...).
- Keeps recording when the source app is minimized (the app is hidden instead,
  and comes back from the taskbar or Alt+Tab).
- More frame rates (1 to 120 fps), and the status line shows the frame rate
  actually captured when the PC can't keep up.
- MP4: tries several encoder setups, then ffmpeg if installed, before falling
  back to AVI. Test MP4 button. Log file at
  `%APPDATA%\SectionRecorder\log.txt`.
- Ctrl+Alt+H shows apps hidden while recording.

## 1.4.0
- Auto-save every N minutes (the recording is split into parts).
- Auto-stop: stop when a saved target screen appears, the area changes, or
  the picture freezes.

## 1.3.0 and earlier
- Record a chosen section of an app window, with Start, Pause and Stop, even
  when the window is resized or covered.
- Section picker that highlights the parts of the app under the mouse.
- Move finished recordings to Google Drive.
- MP4 or AVI. Versioned exe with an icon.
