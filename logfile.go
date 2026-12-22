package main

import "os"

// A log file larger than this at the start is renamed to <name>.old.
const logFileLimit = 10 << 20

// openLogFile opens the log for appending.
// shortcut: the size is checked only here, so a program that runs for months
// grows the file past the limit; rotate while running if that bothers anyone.
func openLogFile(path string) (*os.File, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > logFileLimit {
		if err := os.Rename(path, path+".old"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}
