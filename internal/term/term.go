// Package term decides once whether output may be coloured.
package term

import "os"

// Colour reports whether f should get ANSI colours: NO_COLOR disables them,
// FORCE_COLOR or CLICOLOR_FORCE enable them, otherwise only a terminal that is
// not TERM=dumb gets them. Checking the file mode needs no system calls
// beyond fstat, so it works the same on Linux, macOS and Windows.
func Colour(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if v := os.Getenv("FORCE_COLOR"); v != "" && v != "0" {
		return true
	}
	if v := os.Getenv("CLICOLOR_FORCE"); v != "" && v != "0" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
