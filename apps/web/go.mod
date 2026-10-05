// This empty module keeps the Go tool out of the frontend: without it,
// `go test ./...` / `go vet ./...` at the repository root also walk
// node_modules, where some npm packages ship stray .go files.
module github.com/mikuta0407/m-mail/apps/web

go 1.26
