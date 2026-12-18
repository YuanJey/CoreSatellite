package chartassets

import "embed"

// Files holds the chart library shared by both live dashboards.
//
//go:embed assets/vendor
var Files embed.FS
