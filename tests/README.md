# Fedlite tests

Run these commands from the Fedlite repository root with the Go version in `go.mod`.

| Command | What it checks |
| --- | --- |
| `go run tests/run.go` | All Go tests in the Fedlite module |
| `go run tests/run.go -run TestMCP ./internal/mcp ./tests` | A focused run of private and integration tests |
| `bash tests/cli_workers.sh` | Host builds of both CLIs, argument validation, PDF, image and Office workers |
| `bash tests/coverage.sh coverage.out` | All of the above plus cross-package coverage and the per-package minimum |
| `go tool cover -html=coverage.out -o coverage.html` | Source lines exercised by the coverage run |

CI uses `bash tests/coverage.sh --report-only coverage.out`. All tests and CLI checks must pass. Packages below 85% generate warnings.

The default coverage check exits unsuccessfully on any test failure or any measured first-party package below 85%. Aim for 90% or higher with tests that assert real outcomes. Coverage is specific to the host platform and build tags. The host iPhone entry point check does not exercise iSH itself.

Keep integration tests in this directory. For private package access, put tests in `tests/_packages/internal/<package>/` with the original Go package declaration. The runner discovers files ending in `_test.go` and uses a temporary Go overlay to compile them alongside their source package. Their working directory is the source package. Go skips directories starting with an underscore during ordinary package discovery.

Plain `go test ./...` runs the private tests through a fallback in `package_suite_test.go`. Use the overlay runner for focused tests, uncached runs, race detection and coverage so flags reach each package. Tests that open local HTTP and WebSocket servers need loopback access.

The vendored libc tests and fixtures stay in their own module under `third_party/modernc_libc/`. They are excluded from Fedlite coverage.

Shared video samples live in `tests/testdata/video`. The old path under `internal/video` is a compatibility link for the Mobile bridge test.
