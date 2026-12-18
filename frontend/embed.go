// Package frontend embeds the built Svelte UI so the app binary in
// cmd/concord-app can serve it. go:embed cannot reach outside the embedding
// package's directory, so the embed lives here, next to dist/.
//
// dist/ is a build artifact: run `npm run build` in this directory before any
// `go build` that links this package.
package frontend

import "embed"

// Dist holds frontend/dist; paths inside it start with "dist/".
//
//go:embed all:dist
var Dist embed.FS
