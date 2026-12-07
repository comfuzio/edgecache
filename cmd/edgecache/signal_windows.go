package main

import "os"

// Windows has no SIGHUP; use POST /reload on the admin port.
func notifyReload(chan os.Signal) {}
