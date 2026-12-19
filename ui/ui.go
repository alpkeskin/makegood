// Package ui holds the built web UI. It is compiled in with the build tag ui,
// after "npm run build" in this folder.
package ui

import "io/fs"

// Files is the content of the built UI, or nil in builds without it.
var Files fs.FS
