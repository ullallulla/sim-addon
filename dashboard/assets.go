// Package dashboard embeds the local dashboard in the service executable.
package dashboard

import "embed"

//go:embed index.html dashboard.css dashboard.js mockup/preview.css mockup/preview.js
var Files embed.FS
