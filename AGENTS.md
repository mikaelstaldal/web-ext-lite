# Repository Guidelines

## Project Structure & Module Organization

`web-ext-lite` is a Go CLI for running, linting, packaging, and signing Firefox WebExtensions.
Root files implement command dispatch (`main.go`) and the `run`, `build`, `lint`, and `sign` commands.
Packages under `internal/` handle Firefox processes and profiles, remote debugging (`rdp`), AMO API
requests (`amo`), manifests, extension linting, and ZIP packaging (`xpi`).
Tests live beside source files as `*_test.go`; fake servers are in `internal/rdp/rdptest` and
`internal/amo/amotest`. Test extensions are created in temporary directories rather than a shared assets folder.
Compiled binaries go in `bin/`.

## Build, Test, and Development Commands

Use the Go version declared in `go.mod` and install `golangci-lint` separately.

- `./build.sh`: checks formatting, builds a static binary, runs all tests, and runs `golangci-lint`.
- `go test ./...`: runs the full Go test suite.
- `go test ./internal/xpi -run TestName`: runs a focused package test.
- `golangci-lint run ./...`: runs the configured source checks.
- `go run . run -s /path/to/extension`: starts an extension in Firefox.
- `go run . build -s /path/to/extension`: packages an extension.

The current build script runs every step unconditionally.

## Coding Style & Naming Conventions

Run `gofmt -w` on changed Go files; use its standard tabs and formatting.
Use lowercase package names, exported `CamelCase` identifiers, and unexported `camelCase` identifiers.
Keep command handling at the root and reusable implementation in the appropriate internal package.
Preserve the standard-library-only dependency model. Wrap errors with context and keep error strings lowercase.
Wrap Markdown paragraphs with soft line breaks at 120 characters or fewer.
Run `shellcheck build.sh` when changing the shell script.

## Testing Guidelines

Use Go's standard `testing` package and name tests `TestBehavior` in `*_test.go` files.
Prefer temporary directories and existing fake servers for deterministic tests.
No numerical coverage threshold is configured. Add regression tests for changed behavior.
Run the optional browser integration test with
`WEB_EXT_LITE_TEST_FIREFOX=/usr/bin/firefox go test -run TestRealFirefox .`.

## Commit & Pull Request Guidelines

The short Git history uses concise, imperative subjects such as “Fix lint warnings for cleanup and error messages”.
Keep commits focused. Describe the problem, resulting behavior, and validation commands in pull requests;
link relevant issues when available. Run the build checks before requesting review.

## Security & Configuration

Pass signing credentials through `WEB_EXT_API_KEY` and `WEB_EXT_API_SECRET`; never commit credentials.
CLI options override corresponding `WEB_EXT_` environment variables.
