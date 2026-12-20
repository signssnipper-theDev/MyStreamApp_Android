#!/bin/bash
# Builds dist/SectionRecorder-v<VERSION>.exe (Windows, 64-bit) from Linux or
# macOS. Needs Go 1.24+ and, for the icon and version info, mingw-w64 windres
# (Debian/Ubuntu: apt install binutils-mingw-w64-x86-64).
set -euo pipefail
cd "$(dirname "$0")"
V=$(tr -d ' \r\n' < VERSION)
IFS=. read -r MA MI PA <<< "$V"

if command -v x86_64-w64-mingw32-windres >/dev/null; then
  sed "/name=\"SectionRecorder\"/s/version=\"[0-9.]*\"/version=\"$MA.$MI.$PA.0\"/" winres/app.manifest > winres/app.gen.manifest
  cat > winres/app.rc <<RC
APP ICON "app.ico"
1 24 "app.gen.manifest"
1 VERSIONINFO
FILEVERSION $MA,$MI,$PA,0
PRODUCTVERSION $MA,$MI,$PA,0
FILEOS 0x40004
FILETYPE 0x1
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904b0"
    BEGIN
      VALUE "Comments", "Records a chosen section of any app window to MP4 or AVI."
      VALUE "FileDescription", "Section Recorder - record part of an app window"
      VALUE "FileVersion", "$V.0"
      VALUE "InternalName", "SectionRecorder"
      VALUE "LegalCopyright", "\251 2026"
      VALUE "OriginalFilename", "SectionRecorder.exe"
      VALUE "ProductName", "Section Recorder"
      VALUE "ProductVersion", "$V.0"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x409, 1200
  END
END
RC
  # (no C preprocessor needed: the .rc above uses no #include or #define)
  printf '#!/bin/sh\nfor a; do f="$a"; done; cat "$f"\n' > winres/nopp.sh && chmod +x winres/nopp.sh
  (cd winres && x86_64-w64-mingw32-windres --preprocessor=./nopp.sh -O coff -o ../rsrc_windows_amd64.syso app.rc)
else
  echo "windres not found: building without icon and version info" >&2
fi

mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X main.appVersion=$V" \
  -o "dist/SectionRecorder-v$V.exe" .
echo "Built dist/SectionRecorder-v$V.exe"
