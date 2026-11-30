package main

// Журнал nym_vanity.log (рядом с программой или в %APPDATA%\NymVanity).
// Туда же Go пишет аварийный вывод (debug.SetCrashOutput), включая падения в драйвере.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"
)

var (
	logMu   sync.Mutex
	logFile *os.File
	logRole = "main"
)

func logPath() string { return filepath.Join(dataDir(), "nym_vanity.log") }

func initLog(role string) {
	logRole = role
	p := logPath()
	if role == "main" {
		if fi, err := os.Stat(p); err == nil && fi.Size() > 2<<20 {
			os.Remove(p)
		}
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	logFile = f
	debug.SetCrashOutput(f, debug.CrashOptions{})
	logf("=== start v%s pid %d", version, os.Getpid())
}

func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, "%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05.000"), logRole, fmt.Sprintf(format, a...))
}
