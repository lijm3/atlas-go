# Repository Guidelines

## Project Structure & Module Organization

This is a Go module named `atlas`. Command entry points live under `cmd/`: `cmd/atlas-repl` is the local REPL scaffold and `cmd/llmsmoke` is an end-to-end LLM smoke tool. Shared implementation belongs in `internal/`, split by responsibility: `config` loads runtime environment settings, `llm` handles client/SSE behavior, `loopctl` contains loop and budget controls, `pathutil` provides path helpers, and `tools` implements tool dispatch and integrations. Tests sit beside the package code as `*_test.go` files. Generated binaries such as `atlas-repl.exe` should not be treated as source.

## Build, Test, and Development Commands

- `go test ./...` runs all unit tests across the module.
- `go test ./internal/tools -run TestName` runs a focused package test.
- `go run ./cmd/atlas-repl` starts the REPL scaffold and prints loaded configuration.
- `go run ./cmd/llmsmoke` performs a live LLM smoke test; it requires `ANTHROPIC_AUTH_TOKEN`.
- `go build ./cmd/atlas-repl` builds the REPL command for the current platform.
- `gofmt -w .` formats all Go source files before review.

## Coding Style & Naming Conventions

Use standard Go formatting and idioms. Keep package names short and lowercase, and keep exported identifiers documented when they are part of package-facing behavior. Prefer table-driven tests for multi-case logic. Environment variables are uppercase with underscores, matching `internal/config/settings.go` examples such as `MODEL_NAME`, `MAX_TOKENS`, and `LLM_STREAM`.

## Testing Guidelines

Use Go's built-in `testing` package. Place tests in the same package directory as the code they cover and name files `*_test.go`. Name test functions `TestXxx` and keep fixtures local unless they are reused broadly. Run `go test ./...` before submitting changes; add focused tests when changing parsing, dispatch rules, configuration defaults, loop detection, or tool behavior.

## Commit & Pull Request Guidelines

Git history is not available in this checkout, so use concise imperative commit subjects such as `Add loop budget tests` or `Fix SSE delta parsing`. Pull requests should describe the behavioral change, list test commands run, and call out any configuration or credential requirements. Include screenshots or terminal output only when changing CLI-visible behavior.

## Security & Configuration Tips

Do not commit API tokens or local secrets. Configure live LLM calls with environment variables, especially `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, and `MODEL_NAME`. Keep smoke tests separate from unit tests when they require network access or paid credentials.
