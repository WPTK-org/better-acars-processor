package core

// SetRestrictFile replaces what CreatePrivateFile does to restrict the file, and
// returns the function that puts it back.
func SetRestrictFile(f func(string) error) (restore func()) {
	old := restrictFile
	restrictFile = f
	return func() { restrictFile = old }
}

// ErrNoPermissions is what a file system without permissions answers.
var ErrNoPermissions = errNoPermissions

// Settle counts a reservation whose request failed with err.
func Settle(r *reservation, err error) { r.settle(0, err) }
