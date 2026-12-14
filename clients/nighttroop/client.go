// Package nighttroop is a client of Nighttroop's public API, generated from its OpenAPI schema, openapi.json, whose
// request and response bodies are JSON Schema. The schema is public, so it has only the /api/... endpoints: creating a
// site, and a site's Nightscout API. The other endpoints are private. Add an endpoint to openapi.json and run go
// generate to use it.
package nighttroop

//go:generate go tool oapi-codegen -generate types,client -package nighttroop -o client.gen.go openapi.json
