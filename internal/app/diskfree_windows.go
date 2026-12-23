package app

import "golang.org/x/sys/windows"

// freeBytes is how much the account that runs the program may still write in
// the file system that holds dir, which its quota counts.
func freeBytes(dir string) (uint64, error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(path, &available, &total, &free); err != nil {
		return 0, err
	}
	return available, nil
}
