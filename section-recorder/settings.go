package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// settings are remembered between runs in %APPDATA%\SectionRecorder\settings.json
type settings struct {
	SaveFolder       string `json:"saveFolder"`
	FPS              int    `json:"fps"`
	Mode             int    `json:"mode"`
	KeepOnTop        bool   `json:"keepOnTop"`
	DriveEnabled     bool   `json:"driveEnabled"`
	DriveFolder      string `json:"driveFolder"`
	Format           int    `json:"format"`
	AutoSave         bool   `json:"autoSave"`
	AutoSaveIdx      int    `json:"autoSaveIdx"`
	AutoStop         bool   `json:"autoStop"`
	Trigger          int    `json:"trigger"`
	HoldIdx          int    `json:"holdIdx"`
	Sens             int    `json:"sens"`
	Target           string `json:"target,omitempty"` // saved target screen (base64 thumbnail)
	BadMP4           []int  `json:"badMp4,omitempty"` // MP4 encoders that hung on this PC
	KeepMinimizedOff bool   `json:"keepMinimizedOff"` // "Keep recording when the app is minimized" unticked
}

func settingsPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "SectionRecorder", "settings.json")
}

func loadSettings() settings {
	s := settings{FPS: 30, Format: fmtMP4, AutoSaveIdx: 2, HoldIdx: 2, Sens: 1}
	b, err := os.ReadFile(settingsPath())
	if err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func saveSettings(s settings) error {
	p := settingsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(p, b, 0o644)
}

// detectDriveFolder looks for Google Drive for desktop's "My Drive" folder.
// Streaming mode shows up as a drive letter (usually G:), mirror mode as a
// folder in the user's profile.
func detectDriveFolder() string {
	isDir := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	}
	for c := 'D'; c <= 'Z'; c++ {
		p := fmt.Sprintf("%c:\\My Drive", c)
		if isDir(p) {
			return filepath.Join(p, "Section Recordings")
		}
	}
	home, _ := os.UserHomeDir()
	if h := os.Getenv("USERPROFILE"); h != "" {
		home = h
	}
	for _, p := range []string{
		filepath.Join(home, "My Drive"),
		filepath.Join(home, "Google Drive", "My Drive"),
		filepath.Join(home, "Google Drive"),
	} {
		if isDir(p) {
			return filepath.Join(p, "Section Recordings")
		}
	}
	return ""
}

// moveFile moves src into dstDir (copying across drives) and returns the new path.
// It never overwrites: a clashing name gets " (2)", " (3)" and so on.
func moveFile(src, dstDir string) (string, error) {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Base(src)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	dst := filepath.Join(dstDir, base)
	for i := 2; ; i++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		dst = filepath.Join(dstDir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
	if err := os.Rename(src, dst); err == nil {
		return dst, nil
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	out, err := os.Create(dst)
	if err != nil {
		in.Close()
		return "", err
	}
	_, err = io.Copy(out, in)
	in.Close()
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return "", err
	}
	os.Remove(src)
	return dst, nil
}
