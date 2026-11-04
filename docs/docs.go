// Package docs embeds the friends' quick start, which the service shows at /guide: the same file that ships in the
// release zip, so the page always matches the installed version.
package docs

import _ "embed"

//go:embed FRIENDS.md
var Friends string
