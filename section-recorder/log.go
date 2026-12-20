package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// A small log file for troubleshooting, next to the settings:
// %APPDATA%\SectionRecorder\log.txt. It is rotated to log.txt.old at 1 MB.

var logMu sync.Mutex

func logPath() string { return filepath.Join(filepath.Dir(settingsPath()), "log.txt") }

func logf(format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	p := logPath()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		os.Rename(p, p+".old")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
}
