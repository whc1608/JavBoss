# Repository Guidelines

## General Principles

- Choose the simplest design that meets current requirements. Reuse existing mechanisms before introducing new abstractions.
- Fix a problem in the smallest part of the application that can fully address it. Move logic into shared infrastructure only when it serves a concrete shared responsibility.
- Account for JavBoss's primarily local, single-user usage when evaluating concurrency and caching. Weigh likelihood, impact, and maintenance cost. Protect user files and data against loss, accidental deletion, and incorrect writes.
- Prefer invalidation and refetching when inexpensive. Before adding version tracking or general synchronization mechanisms, explain which concrete problem the existing mechanisms cannot solve.
- Do not modify README files unless the user explicitly requests it.
- Keep generated files and runtime data out of commits unless a release workflow explicitly requires them. Examples include `data/`, `web/dist/`, `scripts/cli/build/`, `release/`, `screenshot/`, `temp/`, and `.gocache/`.

## Branch Management

- Remotes: `origin` is the upstream repository (`Solr159/JavBoss`, read-only); `fork` is the personal fork (`whc1608/JavBoss`). GitHub pushes need the proxy: `git -c http.proxy=http://127.0.0.1:7897 push ...`.
- `main` mirrors upstream exactly: never develop or commit on `main`, keep local `main` at `origin/main`. Sync it with `git checkout main && git reset --hard origin/main && git -c http.proxy=http://127.0.0.1:7897 push --force-with-lease fork main`, then return to `dev`. Never delete or rewrite branches on `origin`.
- `dev` is the personal development trunk and tracks `fork/dev`. Do all daily work and commits on `dev`, and push with `git -c http.proxy=http://127.0.0.1:7897 push fork dev`.
- Sync upstream into `dev`: `git fetch origin --prune`, `git checkout dev`, `git merge --no-ff origin/main`, resolve conflicts and verify, then push `fork dev`.
- Temporary branches (`feat/...`, `fix/...`) may be created from `dev` for experiments; confirmed work must be merged or cherry-picked back into `dev` and pushed before the temporary branch is deleted locally and on `fork`.
- Only `main` and `dev` stay long-term locally and on `fork`; delete every other branch (`git branch -D <branch>` and `git push fork --delete <branch>`).

## Project Structure

- **Backend** — `cmd/server` starts the Go server and background jobs. `cmd/javprovider` exercises provider lookups. Keep application logic in the relevant domain under `internal/`, HTTP handlers in `internal/api`, persistence in `internal/db`, and models in `internal/models`.
- **Online sources** — `internal/jav/online` resolves external streams (`Resolve`/`ResolveFresh`) and implements the server-side HLS relay (`RewriteHLSPlaylist`, `FetchHLSResource`, `WarmHLSPlaylist`). Handlers live in `internal/api/jav_online_api.go` and `jav_online_hls_api.go`.
- **Reviews** — `internal/jav/reviews` fetches JavDB app-API short reviews; cached in table `jav_review_cache` (`internal/db/jav_review_cache.go`, model `internal/models/jav_review_cache.go`).
- **Frontend** — `web/` contains the React application built with Vite, Tailwind, and Zustand.
- **Browser extension** — `browser-extension/` contains the unpacked extension and its tests.
- **Mobile client** — companion Android repository at `F:\myWorkspace\CodeBuddy\javboss-phone` (Kotlin/Compose), consuming the same REST API. See "Mobile Client" below.
- **Tooling** — `scripts/cli.sh` wraps the Node CLI in `scripts/cli/`. The directories `bin/`, `internal/bin/`, and `modernz/` contain bundled runtime assets.

## Linkage Overview

- Request path: mobile/Web client → Go REST API (`internal/api`, session-cookie auth) → domain packages (`internal/jav/{scrape,online,reviews}`, `internal/db`) → SQLite in `data/` plus external sites (JavDB, Javxy, Jable, provider HLS CDNs).
- Online playback path (phone): detail screen → `GET /jav/items/:id/online-stream` (returns provider, stream URL, `relay_token`) → when the client is on a LAN server and the source is HLS, player requests `GET /jav/online-hls/index.m3u8?u=&ref=&t=` → rewritten playlist points at `/jav/online-hls/res?pid=&i=&t=` → server fetches, caches, and returns segments.
- Reviews path: detail "评论" tab → `GET /jav/items/:id/reviews` → movie-id resolution + signed JavDB app API → `jav_review_cache` → client paging.

## Online Streaming and Reviews

- `GET /jav/items/:id/online-stream` accepts `refresh=1` to bypass lookup caches. Providers are tried in order Javxy then Jable; cache both successful and failed lookups per provider (negative TTL ~5 min), invalidate both on `Refresh`. Only accept a Jable search result whose slug matches the normalized code prefix. `curlFetch` uses the system HTTP proxy environment when set; native fetch otherwise.
- HLS relay routes are mounted outside the cookie-auth group (`registerOnlineHLSRelayRoutes`); authorization is the short-lived capability token `t` from `relay_token`, so never put session cookies in relay URLs. Playlist rewriting creates session-scoped resource references (`pid`/`i`) and rewrites master/media playlists and URI attributes; keep playlists `Cache-Control: no-store`. Return explicit `Content-Length` on playlists and segments — libVLC via the phone's loopback proxy fails on chunked responses.
- Relay caching: playlist L2 cache with singleflight, bounded in-memory segment cache with parallel prefetch of leading segments, and background `WarmHLSPlaylist` triggered right after resolving an HLS source. Keep cache TTLs/session limits bounded; these are single-user optimizations.
- `GET /jav/items/:id/reviews` query params: `sort=hotly|recently` (default `hotly`), `page`, `limit` (1..50, default 20). Resolve the JavDB movie id from the code, sign app-API requests with a persisted device registration (`internal/jav/reviews/sign.go`, `client.go`), fall back to JavDB HTML search (`internal/jav/scrape/javdb/search_html.go`) when needed, and apply cache freshness in `service.go`. Encode empty results as `[]`, never `null`. Requires session auth; return 404 when the item has no code and localized 502 on upstream failure.

## Backend Guidelines

### Go and API Design

- Use short, descriptive names for variables, parameters, and receivers in production code and tests. Avoid ambiguous single-letter names such as `m` or `j`.
- Keep package names lowercase and files focused on their package's responsibilities. Run `gofmt -w` on changed Go files and keep imports and module dependencies tidy.
- Pass context as the first argument. Wrap errors with lowercase messages and log through `internal/common/logging`.
- Follow existing REST resource conventions such as `/videos`, `/tags`, and `/directories`. Document query parameters for new endpoints.

### Database Migrations

- Never modify existing migration files. Add a new file under `internal/db/migrations/` for every schema or data migration, including corrections to column order.
- After each migration, verify the actual database schema against the structs and GORM tags in `internal/models`. Check tables, columns, types, nullability, defaults, indexes, unique constraints, foreign keys, and join tables.
- Treat any drift as a migration bug. Correct the new migration or model definitions and verify an exact match before considering the change complete.

## Frontend Guidelines

### Module Boundaries

Paths in this section are relative to `web/`.

## PowerShell on Windows

- Always run PowerShell scripts and commands with PowerShell 7 (`pwsh`), never Windows PowerShell 5.1 (`powershell.exe`, the `C:\WINDOWS\System32\WindowsPowerShell\v1.0\` copy).
- Standard invocation: `pwsh -NoProfile -ExecutionPolicy Bypass -File <script>`.
- Reason: 5.1 reads UTF-8 without BOM as GBK, so Chinese literals in scripts fail with `The string is missing the terminator`, and PS7-only syntax (`&&`, `??`, ternary, `-Parallel`) is unsupported.
- If a command is found already running under `powershell.exe`, restart it with `pwsh` instead of adding encoding workarounds.

## Coding Style & Naming Conventions
- Go: Use short, descriptive names for variables, parameters, and method receivers in both production code and tests. Avoid ambiguous single-letter names like `m` or `j`.
- Go: run `gofmt -w` and keep imports/go mod tidy; use context as first arg, return wrapped errors with lower-case messages, and log via `internal/common/logging`. Keep package names lowercase and files scoped to their package.
- Frontend: functional React components in PascalCase (`VideoGrid.jsx`), hooks/helpers camelCase. Keep styles in Tailwind/`index.css`; prefer colocated component styles. Format with `npm run format` / `npm run format:check`; lint with `npm run lint`.
- Naming: API routes are RESTful (`/videos`, `/tags`, `/directories`); keep new endpoints consistent and document query params.
- Do not modify README files unless the user explicitly requests it.

- Place business code in `src/features/<domain>/` under its owning domain, even when other domains reuse it. Use `components/`, `hooks/`, and `api.js` for components, hooks, and API helpers. Keep `src/api.js` as a compatibility barrel.
- Reserve `src/shared/ui` and `src/shared/hooks` for domain-independent code. They must not import feature modules, application state, or API clients. Pass business data and callbacks through props or hook arguments.
- Place application layout in `src/app/layout` and route composition in `src/routes`. Do not recreate top-level `src/components` or `src/hooks` directories.
- Keep navigation, history, scroll restoration, and page shortcuts in `src/navigation`. Colocate navigation contexts with their hooks.
- Coordinate data loading in `src/query`. Compose shared state in `src/store.js` and `src/state`.

### Components and Interactions

- Use functional React components in PascalCase and camelCase for hooks and helpers. Prefer colocated Tailwind styles and use `src/index.css` for shared styles.
- Check React, existing component libraries such as MUI, native HTML, and CSS before implementing custom behavior. Prefer configuration and composition over custom event tracking, focus management, timers, or state machines.
- When custom behavior is necessary, explain the gap it fills and preserve built-in accessibility and interactions.
- Keep drafts local to the editing session. Preserve user input across unrelated data refreshes. Close or reset the editor when its target or relevant navigation context changes. Prefer React component identity and lifecycle for local state.

### UI Design and Visual Density

- Use a compact desktop layout.
- Use 16px semibold dialog titles, 13px body and form text, 12px button and secondary text, and 16–18px icons.
- Target 34–36px inputs, 30–32px options and 28–32px buttons for single-line content. Use 8–12px gaps and 16–20px dialog padding.
- Reuse MUI theme defaults and shared controls. Preserve explicit component sizes and match native controls to the theme.
- Check dropdowns and narrow layouts in the browser. Allow text to wrap and preserve keyboard focus and touch targets.

### Server Data and State Ownership

- Normalize only entity fields that require consistency across views. Keep collection membership, ordering, pagination, aggregates, and scope-dependent associations with the queries that own them.
- Propagate shared field changes through the entity layer. Refresh or invalidate affected lists and details when a mutation changes results that field updates alone cannot capture.
- Update only fields for which a response is authoritative. Interpret omissions according to the endpoint's contract and respect the request's query and directory scope.
- Use stable IDs and existing request lifecycle mechanisms to prevent stale responses from overwriting current state.
- Invalidated snapshots may remain visible during a refresh, but must not satisfy a fresh read. Bound cache retention to the useful lifetime of the data.

### Query State and Navigation

- Keep one source of truth for committed queries, separate from drafts and server data. Derive URLs, requests, and filter counts consistently from the committed query.
- User commands atomically commit query state and update history. History navigation restores state without write-back loops.
- Verify navigation consistency and browser API compatibility on plain HTTP LAN deployments.

## Mobile Client (javboss-phone)

- Local repo: `F:\myWorkspace\CodeBuddy\javboss-phone`; `origin` is the user's fork `whc1608/javboss-phone`, `upstream` is `zsdcxd/javboss-phone`. GitHub push requires proxy: `git -c http.proxy=http://127.0.0.1:7897 push origin dev`.
- Stack: single-activity Jetpack Compose app (`com.javboss.phone`, minSdk 26, targetSdk 35), Retrofit + kotlinx.serialization, DataStore settings/session, media3 ExoPlayer + libVLC, NanoHTTPD local proxy. Package layout: `data/` (`api/`, `api/dto/`, `localproxy/`, repositories, managers), `navigation/`, `ui/<feature>/` (`videos`, `works`, `javlist`, `favorites`, `history`, `detail`, `player`, `mine`, `login`, `main`, `components`, `theme`), `ui/components/Common.kt` for shared cards.
- Edge-to-edge is enabled globally in `MainActivity`; every top-level screen must apply `statusBarsPadding()` and `navigationBarsPadding()`. Fullscreen dialog/player code must not override decor-fitting state.
- Playback architecture (`ui/player`): one Compose control layer (`PlayerScreen`) and two engines behind `UnifiedPlayerStage`/`PlayerEngine`. ExoPlayer is default (transparent outlined captions via `CaptionStyleCompat`, 4xx no-retry `LoadErrorHandlingPolicy`, larger buffers); libVLC is fallback for formats ExoPlayer cannot play. Local-source requests from libVLC go through `AuthProxy` (loopback NanoHTTPD, same-origin only, injects session cookie via `proxyUrl`/`proxyPathUrl`); ExoPlayer uses direct/HLS server URLs first.
- Online playback: remote sources bypass `AuthProxy` with provider `Referer`. When the server is LAN-proxied (HLS source via server, `proxiedStream == true`, non-empty `relayToken`), `ApiClient.onlineHlsIndexUrl` builds `/jav/online-hls/index.m3u8?u=&ref=&t=` relay URLs; otherwise use the upstream URL directly. Online stalls over 10s after playback started (20s before first frame) trigger up to 2 automatic source/engine switches with position carry-over (`PlayerScreen`/`PlayerViewModel`).
- Detail page conventions: cover play button is the only primary play entry (`resumePositionMs` starts only when >1000ms and <95% watched); sample images collapsed by default; metadata chips row with plain-text "编辑" on the right; action row order: 收藏 → ♥ rating (always visible, opens full-screen `EditDialog`) → 在线/本地 toggle; no duplicate "继续播放" button.
- Navigation/back: non-作品 tabs return to 作品 tab first; on 作品 tab first back shows "再按一次退出" overlay (+2s timeout), second back calls `moveTaskToBack(true)` so the Activity state is preserved (no refetch/random reshuffle).
- Build: always use JDK 21 (`JAVA_HOME=C:\Java\jdk-21`, PATH prefixed); JDK 25 breaks the Kotlin compiler with `IllegalArgumentException: 25.0.4.1`. The warm Gradle home is `D:\DevKit\Gradle\.gradle` (~2 GB, Gradle 8.9 + all deps; also pinned `org.gradle.java.home=C:/Java/jdk-21` in its `gradle.properties` and persisted as user env `GRADLE_USER_HOME`). Never let a build fall back to the cold `C:\Users\whc20\.gradle` — that re-downloads Gradle 8.9 and every dependency. Run offline by default: `GRADLE_USER_HOME=D:\DevKit\Gradle\.gradle`, `.\gradlew.bat assembleDebug --offline --console=plain --no-daemon` from the phone repo root. `local.properties` must use forward slashes (`sdk.dir=D:/DevKit/Android/LocalAppData-Android/Sdk`); backslashes are eaten as escapes and break the SDK path. ABI splits are enabled with `universalApk`; debug/release share `keystore.properties` signing when present (never commit it). Outputs in `app/build/outputs/apk/debug/` (`app-arm64-v8a-debug.apk`, `app-armeabi-v7a-debug.apk`, `app-x86_64-debug.apk`, `app-universal-debug.apk`). The phone repo carries its own local-only `AGENTS.md` with the complete build checklist.
- App identity: application name `JavBoss`; adaptive launcher icon is vector `app/src/main/res/drawable/ic_launcher.xml` (deep-blue gradient, gold crown, coral play triangle) referenced from `mipmap-anydpi-v26/ic_launcher.xml` — keep icons as pure vector paths, no bitmap resources.
- Deliverable default: build locally and report the APK path. Send the APK to the phone via QQ only when the user explicitly asks; that flow belongs to the personal `send-apk-to-phone` skill.
- Testing is emulator verification through the `tinydroid` MCP tools (device `localhost:5555`), not Gradle unit tests and not compile-only: `td_connect` → `td_install` the arm64 APK (`app/build/outputs/apk/debug/app-arm64-v8a-debug.apk`; only arm64-v8a accepted) → `td_start` package `com.javboss.phone` → `td_ui_dump`/`td_tap`/`td_swipe`/`td_input_text` to drive → `td_screenshot` to inspect → `td_logcat` for errors. The phone repo's local `AGENTS.md` has the full checklist. Known limitation: libVLC fails to open the local HTTP proxy on the emulator; verify playback with ExoPlayer.

## Local Windows Build and Deployment

- Local toolchain (machine-specific, do not commit): Go `D:\DevKit\Go\bin`, MinGW-w64 gcc `D:\DevKit\WinLibs\mingw64\bin`, `GOPATH=D:\DevKit\GoPath`, `GOCACHE=D:\DevKit\GoCache`, `GOPROXY=https://goproxy.cn,direct`, `CC=x86_64-w64-mingw32-gcc`, `CGO_ENABLED=1`. Never place MinGW under a path containing spaces (gcc link fails with `cannot find D:/Program`, even via junction); Go itself handles spaces fine.
- One-step local deploy: `pwsh -NoProfile -ExecutionPolicy Bypass -File scripts/deploy-local.ps1` (options: `-SkipFrontend` backend-only, `-SkipBackend` frontend-only, `-NoRestart`, `-DeployDir`, `-Version`, `-Parallel`). It runs `npm run build` in `web/`, builds `cmd/server` with `-ldflags="-s -w -X main.buildMode=release -X javboss/internal/common.Version=$Version -H windowsgui"`, stops the deployed process, backs up/replaces `javboss.exe`, mirrors `web\dist`, starts it, and polls `http://127.0.0.1:8655/healthz` for a 200 with the `X-JavBoss` header.
- `-X main.buildMode=release` is mandatory for the deployed binary; otherwise port falls back to 17654, baseDir is not the exe directory, and single-instance lock/tray control stop working.
- Deployed instance lives in `D:\Software\javboss` on port 8655; credentials stay out of the repository. Never install upstream auto-updates on this custom build — they overwrite local features.
- Readiness check is `GET /healthz`; `/api/system/version` does not exist, so a 404 there does not mean the server is down.
- CI (`build.yml` on `whc1608/JavBoss`, run against `dev` with `-f branch=dev`) is only for release artifacts; routine iteration uses the local deploy script.

## Testing and Validation

- Test observable behavior and business rules. Add regression coverage for reproducible bugs and important workflows. Avoid coupling tests to implementation details or building elaborate test infrastructure for speculative edge cases.
- Place table-driven Go tests in nearby `_test.go` files. Prefer integration tests for `internal/db` and `httptest` for handlers.
- Keep frontend tests under `web/tests/`, mirroring source paths and names where practical.
- Run focused checks during development. Before a PR, run the checks for each affected area. For Go commands, set `export GOCACHE="$(pwd)/.gocache"` from the repository root.
- For backend streaming/review work, run focused package tests first: `go test ./internal/jav/online/ ./internal/jav/reviews/ ./internal/api/ ./internal/db/`. Migrations must keep `TestMigratedSchemaMatchesGormModels` green. Handler tests swap package-level function variables (for example `javReviewsHandler`) with `httptest` instead of calling real providers; HLS rewrite tests assert the `index.m3u8?u=&ref=&t=` / `res?pid=&i=&t=` URL shapes.
- Phone verification is Tinydroid-emulator-driven: build, `td_install` the arm64 APK, drive the actual screen with `td_ui_dump`/`td_tap`/`td_swipe`, and inspect via `td_screenshot`/`td_logcat`; compiling or `testDebugUnitTest` alone is not acceptance for UI/interaction changes.

| Area | Working directory | Checks |
| --- | --- | --- |
| Backend | Repository root | `go vet ./...`, `go test ./...`, `go build ./cmd/...` |
| Online/Reviews | Repository root | `go test ./internal/jav/online/ ./internal/jav/reviews/ ./internal/api/ ./internal/db/` |
| Frontend | `web/` | `npm test`, `npm run lint`, `npm run format:check`, `npm run build` |
| CLI | `scripts/cli/` | `npm test`, `npm run build` |
| Browser extension | Repository root | `node --test browser-extension/tests/*.test.js` |
| Mobile client | `F:\myWorkspace\CodeBuddy\javboss-phone` | `gradlew.bat assembleDebug` (JDK 21, warm Gradle home) → Tinydroid `td_install`/`td_start`/`td_ui_dump`/`td_screenshot` |

Use `npm run format` in `web/` to apply frontend formatting. For browser tests, check for skipped cases and set `CHROME_BIN` to Chrome for Testing when needed.

See [DEVELOPMENT.md](DEVELOPMENT.md) for setup, local development, and release commands. See [PR checks](.github/workflows/pr-checks.yml) for CI prerequisites and platform-specific checks.
