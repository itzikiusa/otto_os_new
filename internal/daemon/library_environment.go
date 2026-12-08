package daemon

import "os"

// libraryEnvironment captures the same explicit environment format as the
// other daemon hosts. A nil list snapshots the process once; an explicit list
// stays authoritative. HOME remains the composition root's selected home.
func libraryEnvironment(options BootOptions) func(string) (string, bool) {
	environment := options.Environment
	if environment == nil {
		environment = os.Environ()
	}
	var home string
	var homeOK bool
	if options.Home != nil {
		home, homeOK = options.Home()
	} else {
		var e error
		home, e = os.UserHomeDir()
		homeOK = e == nil && home != ""
	}
	lookup := capturedMCPLookup(environment, home)
	return func(key string) (string, bool) {
		if key == "HOME" {
			return home, homeOK
		}
		return lookup(key)
	}
}
