FEDERaiDE Architecture & iPhone/iSH Rules

This repository builds both the desktop CLI (`./cmd/federaide`) and the iPhone/iSH binary (`./cmd/iphone` -> `./federaide-iphone`). Never break `./cmd/iphone` or regress iSH compatibility when modifying shared packages.

## Required UI Text Catalog

Every UI update must route all new or changed user-facing text through `internal/tui/ui_text.csv`. This rule applies on every platform and covers labels, menus, prompts, placeholders, shortcut descriptions, tooltips, status lines, notifications, errors, and CLI output. Use a stable catalog key and the existing lookup for each message. Keep complete sentences and format strings in the catalog, preserving format placeholders and literal command syntax across translations. Pass user content, filenames, tool output, and other dynamic values as data.

Before each Git commit, review the changes being committed against `internal/tui/ui_text.csv`. Verify that every new or changed user-facing message is reflected in the catalog and include any missing catalog updates in the same commit.

## 1. Build & Runtime Target (`buildiphone.sh`)
- Build command:
  ```sh
  GOEXPERIMENT=nogreenteagc GOOS=linux GOARCH=386 GO386=softfloat CGO_ENABLED=0 \
      go build -trimpath -ldflags="-s -w -checklinkname=0 -X main.buildStamp=$STAMP -X runtime.godebugDefault=asyncpreemptoff=1" -o federaide-iphone ./cmd/iphone
  ```
- **Pure Go only (`CGO_ENABLED=0`)**: Do not introduce CGO or external C/native dependencies. Avoid adding new Go module dependencies unless strictly unavoidable.
- **32-bit `linux/386` + `GO386=softfloat`**: All `int` values are 32-bit. Floating-point math is software-emulated and expensive.
- **`GOMAXPROCS(1)` + `asyncpreemptoff=1` + `nogreenteagc`**: Single OS thread with asynchronous preemption disabled. Long CPU loops will starve the TUI, signal handlers, and `Ctrl+C` unless they yield cooperatively (`runtime.Gosched()`).
- **`pidfd` disabled (`cmd/iphone/pidfd_ish.go`)**: `os.checkPidfdOnce` is stubbed via `//go:linkname` (requires `-checklinkname=0`) because iSH does not implement `pidfd` syscalls.

## 2. CRITICAL: iSH Memory Limit & `MADV_DONTNEED` Hazard
`cmd/iphone/main.go` sets `debug.SetMemoryLimit(120 << 20)` (120 MiB) and `debug.SetGCPercent(-1)` to stay under iOS Jetsam limits and avoid frequent softfloat GC pauses.

- **NEVER call `debug.FreeOSMemory()`** in code that runs on iPhone/iSH.
- **NEVER let the main `federaide-iphone` process hit ~114–120 MiB heap** (which wakes Go's background scavenger `bgscavenge`).
- **Why**: iSH's `sys_madvise` is a no-op that returns `0` without zeroing pages on `MADV_DONTNEED`. Go's `mheap` marks scavenged spans as OS-zeroed and skips `memclrNoHeapPointers` on reuse. Subsequent channel allocations (`make(chan ...)`, e.g., `time.NewTimer` in `bubbles/cursor.BlinkCmd`) then inherit non-zero garbage in `hchan.bubble`, causing:
  `fatal error: receive on synctest channel from outside bubble`.
- **Mandatory pattern for bursty/heavy allocations (PDF rendering, PDF generation, large image processing)**:
  - Offload heavy work to a short-lived worker subprocess (`--render-pdf`, `--make-pdf`) via `os.Executable()`.
  - Intercept worker flags at the **very top** of `cmd/iphone/main.go` **before** calling `debug.SetMemoryLimit(120 << 20)`.
  - In workers, set `runtime.GOMAXPROCS(1)` and `debug.SetGCPercent(-1)` *without* `SetMemoryLimit` (so `bgscavenge` never triggers `MADV_DONTNEED`), call `runtime.GC()` + `runtime.Gosched()` between pages/images, stream outputs to disk, and exit so iOS reclaims 100% of worker RAM.

## 3. UI Responsiveness & Softfloat Optimizations
- **Never block Bubble Tea's `Update()` loop**: `Hooks` sends via `p.Send(...)` which is unbuffered. Any synchronous work in `Update()` or `SubmitPrompt` freezes spinners, logs, and `Ctrl+C`.
  - Prompt attachment expansion (`&file`, `&folder`, `&doc.pdf` via `tools.ExpandAmpersandRefsContext`) runs asynchronously in `orchestrator.SubmitPrompt` with `o.runningAgents` pre-reserved so `IsBusy()` and `Ctrl+C` abort work immediately.
- **Avoid softfloat & ANSI overhead (`cmd/iphone/main.go`, `internal/tui/`)**:
  - `lipgloss.SetColorProfile(termenv.TrueColor)` prevents 240× `go-colorful` `DistanceHSLuv` softfloat loops.
  - `tui.SetIPhoneMode(true)` enables `animPlainMode` (no per-frame RGB gradient blending), caps spinner ticks at `5 FPS` (vs `12 FPS`), throttles `aiDeltaMsg` redraws to `150ms`, uses compact plain-ANSI completion popups, and prefers inline flows (`/onboarding`, `/edit_agent`, `/settings` summaries) over `huh` full-screen modals.
- **Integer pixel loops**: Image downscaling (`downscaleImageInt` in `internal/tools/mkpdf.go`) must use integer fixed-point indexing rather than per-pixel `float64`.

## 4. PDF & Document Pipeline (`internal/tools/`)
- **PDF -> PNG (`pdf.go`, `tools.SetLowMemoryPDF(true)`)**:
  - iPhone mode renders via `--render-pdf` subprocess at `72 DPI`, `MaxPixels: 1_200_000`, `png.BestSpeed`, cached by SHA-256 + `count.txt` in `~/.fedlite/pdf_pages/`.
  - Desktop runs in-process at `150 DPI`, `MaxPixels: 40_000_000`.
- **Markdown -> PDF (`mkpdf.go`, `pdffont.go`, `pdfmath.go`)**:
  - Pure Go stdlib only (no external PDF/font/Brotli/CSS dependencies).
  - Stream PDF objects directly to a `.tmp` file via `bufio.Writer`; never assemble the whole uncompressed PDF in RAM.
  - In `lowMem` mode: run via `--make-pdf` subprocess, downscale images to max `1200px` / `1_200_000` pixels (desktop: `2400px` / `4_000_000`), use `zlib.BestSpeed` (desktop: `zlib.DefaultCompression`), and `runtime.GC()` + `runtime.Gosched()` after each image/font.
  - Custom fonts (`pdfstyle.css` `@page`, `@font-face`, `@import`, `font-family`): check local/workspace/OS `.ttf`/`.woff` first, then Google Fonts CSS2 API (using `User-Agent: Go-http-client/1.1` to receive `.ttf` URLs, preferring the `latin` / `U+0000-00FF` subset, decoding WOFF1 via `compress/zlib`, capped at `6 MiB`, cached in `~/.fedlite/fonts/`). Built-in Type1 fonts must use exact Adobe AFM width tables and coalesce same-style `Tj` runs.
  - Math (`pdfmath.go`): 2D TeX-style `mathBox` layout using built-in `/Symbol` (`/F13`), Type1 `Times`, and vector PDF paths (with recursion depth cap `> 24`).

## 5. Keystore, Embeddings & Auth Defaults on iPhone
Configured in `cmd/iphone/main.go`:
- `config.SetDisableOSKeychain(true)` + `config.SetLightKDF(true)`: Use encrypted file keystore (`~/.fedlite/keystore.enc.json`) with light Argon2id (`8 MiB, 2 iter, 1 thread`) instead of `64 MiB, 3 iter, 4 threads`.
- `config.SetDefaultEmbeddingProvider("disabled")` + `memory.SetLocalEmbeddingsDisabled(true)`: Local Cybertron/ONNX embeddings are disabled on iPhone; only online embeddings (`gemini` / `openai`) may be enabled via `/settings`.
- `llm.SetPreferDeviceOAuth(true)`: Default ChatGPT OAuth to headless/Safari device-code flow instead of `localhost:1455` callback.

## 6. Verification Checklist
Before finishing any change:
1. `go build ./...` (host build)
2. `bash build.sh iphone` (verify 32-bit `linux/386` `softfloat` `nogreenteagc` `CGO_ENABLED=0` build)
3. Preserve desktop defaults when `lowMemoryPDF` / `iphoneMode` are `false`.
```

To write it straight to your repo root:

```sh
cat <<'EOF' > AGENTS.md
# AGENTS.md — FEDERaiDE Architecture & iPhone/iSH Rules

This repository builds both the desktop CLI (`./cmd/federaide`) and the iPhone/iSH binary (`./cmd/iphone` -> `./federaide-iphone`). Never break `./cmd/iphone` or regress iSH compatibility when modifying shared packages.

## 1. Build & Runtime Target (`buildiphone.sh`)
- Build command:
  ```sh
  GOEXPERIMENT=nogreenteagc GOOS=linux GOARCH=386 GO386=softfloat CGO_ENABLED=0 \
      go build -trimpath -ldflags="-s -w -checklinkname=0 -X main.buildStamp=$STAMP -X runtime.godebugDefault=asyncpreemptoff=1" -o federaide-iphone ./cmd/iphone
  ```
- **Pure Go only (`CGO_ENABLED=0`)**: Do not introduce CGO or external C/native dependencies. Avoid adding new Go module dependencies unless strictly unavoidable.
- **32-bit `linux/386` + `GO386=softfloat`**: All `int` values are 32-bit. Floating-point math is software-emulated and expensive.
- **`GOMAXPROCS(1)` + `asyncpreemptoff=1` + `nogreenteagc`**: Single OS thread with asynchronous preemption disabled. Long CPU loops will starve the TUI, signal handlers, and `Ctrl+C` unless they yield cooperatively (`runtime.Gosched()`).
- **`pidfd` disabled (`cmd/iphone/pidfd_ish.go`)**: `os.checkPidfdOnce` is stubbed via `//go:linkname` (requires `-checklinkname=0`) because iSH does not implement `pidfd` syscalls.

## 2. CRITICAL: iSH Memory Limit & `MADV_DONTNEED` Hazard
`cmd/iphone/main.go` sets `debug.SetMemoryLimit(120 << 20)` (120 MiB) and `debug.SetGCPercent(-1)` to stay under iOS Jetsam limits and avoid frequent softfloat GC pauses.

- **NEVER call `debug.FreeOSMemory()`** in code that runs on iPhone/iSH.
- **NEVER let the main `federaide-iphone` process hit ~114–120 MiB heap** (which wakes Go's background scavenger `bgscavenge`).
- **Why**: iSH's `sys_madvise` is a no-op that returns `0` without zeroing pages on `MADV_DONTNEED`. Go's `mheap` marks scavenged spans as OS-zeroed and skips `memclrNoHeapPointers` on reuse. Subsequent channel allocations (`make(chan ...)`, e.g., `time.NewTimer` in `bubbles/cursor.BlinkCmd`) then inherit non-zero garbage in `hchan.bubble`, causing:
  `fatal error: receive on synctest channel from outside bubble`.
- **Mandatory pattern for bursty/heavy allocations (PDF rendering, PDF generation, large image processing)**:
  - Offload heavy work to a short-lived worker subprocess (`--render-pdf`, `--make-pdf`) via `os.Executable()`.
  - Intercept worker flags at the **very top** of `cmd/iphone/main.go` **before** calling `debug.SetMemoryLimit(120 << 20)`.
  - In workers, set `runtime.GOMAXPROCS(1)` and `debug.SetGCPercent(-1)` *without* `SetMemoryLimit` (so `bgscavenge` never triggers `MADV_DONTNEED`), call `runtime.GC()` + `runtime.Gosched()` between pages/images, stream outputs to disk, and exit so iOS reclaims 100% of worker RAM.

## 3. UI Responsiveness & Softfloat Optimizations
- **Never block Bubble Tea's `Update()` loop**: `Hooks` sends via `p.Send(...)` which is unbuffered. Any synchronous work in `Update()` or `SubmitPrompt` freezes spinners, logs, and `Ctrl+C`.
  - Prompt attachment expansion (`&file`, `&folder`, `&doc.pdf` via `tools.ExpandAmpersandRefsContext`) runs asynchronously in `orchestrator.SubmitPrompt` with `o.runningAgents` pre-reserved so `IsBusy()` and `Ctrl+C` abort work immediately.
- **Avoid softfloat & ANSI overhead (`cmd/iphone/main.go`, `internal/tui/`)**:
  - `lipgloss.SetColorProfile(termenv.TrueColor)` prevents 240× `go-colorful` `DistanceHSLuv` softfloat loops.
  - `tui.SetIPhoneMode(true)` enables `animPlainMode` (no per-frame RGB gradient blending), caps spinner ticks at `5 FPS` (vs `12 FPS`), throttles `aiDeltaMsg` redraws to `150ms`, uses compact plain-ANSI completion popups, and prefers inline flows (`/onboarding`, `/edit_agent`, `/settings` summaries) over `huh` full-screen modals.
- **Integer pixel loops**: Image downscaling (`downscaleImageInt` in `internal/tools/mkpdf.go`) must use integer fixed-point indexing rather than per-pixel `float64`.

## 4. PDF & Document Pipeline (`internal/tools/`)
- **PDF -> PNG (`pdf.go`, `tools.SetLowMemoryPDF(true)`)**:
  - iPhone mode renders via `--render-pdf` subprocess at `72 DPI`, `MaxPixels: 1_200_000`, `png.BestSpeed`, cached by SHA-256 + `count.txt` in `~/.fedlite/pdf_pages/`.
  - Desktop runs in-process at `150 DPI`, `MaxPixels: 40_000_000`.
- **Markdown -> PDF (`mkpdf.go`, `pdffont.go`, `pdfmath.go`)**:
  - Pure Go stdlib only (no external PDF/font/Brotli/CSS dependencies).
  - Stream PDF objects directly to a `.tmp` file via `bufio.Writer`; never assemble the whole uncompressed PDF in RAM.
  - In `lowMem` mode: run via `--make-pdf` subprocess, downscale images to max `1200px` / `1_200_000` pixels (desktop: `2400px` / `4_000_000`), use `zlib.BestSpeed` (desktop: `zlib.DefaultCompression`), and `runtime.GC()` + `runtime.Gosched()` after each image/font.
  - Custom fonts (`pdfstyle.css` `@page`, `@font-face`, `@import`, `font-family`): check local/workspace/OS `.ttf`/`.woff` first, then Google Fonts CSS2 API (using `User-Agent: Go-http-client/1.1` to receive `.ttf` URLs, preferring the `latin` / `U+0000-00FF` subset, decoding WOFF1 via `compress/zlib`, capped at `6 MiB`, cached in `~/.fedlite/fonts/`). Built-in Type1 fonts must use exact Adobe AFM width tables and coalesce same-style `Tj` runs.
  - Math (`pdfmath.go`): 2D TeX-style `mathBox` layout using built-in `/Symbol` (`/F13`), Type1 `Times`, and vector PDF paths (with recursion depth cap `> 24`).

## 5. Keystore, Embeddings & Auth Defaults on iPhone
Configured in `cmd/iphone/main.go`:
- `config.SetDisableOSKeychain(true)` + `config.SetLightKDF(true)`: Use encrypted file keystore (`~/.fedlite/keystore.enc.json`) with light Argon2id (`8 MiB, 2 iter, 1 thread`) instead of `64 MiB, 3 iter, 4 threads`.
- `config.SetDefaultEmbeddingProvider("disabled")` + `memory.SetLocalEmbeddingsDisabled(true)`: Local Cybertron/ONNX embeddings are disabled on iPhone; only online embeddings (`gemini` / `openai`) may be enabled via `/settings`.
- `llm.SetPreferDeviceOAuth(true)`: Default ChatGPT OAuth to headless/Safari device-code flow instead of `localhost:1455` callback.

## 6. Verification Checklist
Before finishing any change:
1. `go build ./...` (host build)
2. `bash build.sh iphone` (verify 32-bit `linux/386` `softfloat` `nogreenteagc` `CGO_ENABLED=0` build)
3. Preserve desktop defaults when `lowMemoryPDF` / `iphoneMode` are `false`.
EOF
