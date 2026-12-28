import { defineConfig, devices } from '@playwright/test';
import { loadRootEnv } from './tests/config/load-root-env';
import { PROD_HOSTS } from './tests/e2e/assert-preconditions';

// Load the repo-root .env.local (TRA-1195). This used to be a bare
// dotenv.config({ path: '.env.local' }), which resolved against the CWD —
// playwright runs from frontend/, so it read frontend/.env.local and found
// nothing. The values arrived from direnv instead, which is why the suite
// passed everywhere a human ran it and failed everywhere else.
loadRootEnv();

const baseURL = process.env.PLAYWRIGHT_BASE_URL || 'http://localhost:5173';
const isRemote = !!process.env.PLAYWRIGHT_BASE_URL;

export default defineConfig({
  testDir: './tests/e2e',

  /*
   * Refuse to start a run whose environment cannot pass it (TRA-1190).
   *
   * Checks that the backend is reachable and that its schema is not behind the
   * migrations it was built with, and fails the whole run naming whichever is
   * unmet. Both states have already produced large, confident failure counts
   * that were triaged as test rot — 89 specs failing identically at 11.3s
   * because login 500'd on an unapplied column, and an earlier run against no
   * backend at all whose mislabelled verdict was then quoted in a commit
   * message as fact.
   *
   * The cost this avoids is not a wasted run. It is a wrong conclusion, which
   * outlives the run and is indistinguishable from a real finding afterwards.
   */
  globalSetup: './tests/e2e/assert-preconditions.ts',

  // IMPORTANT: 30 second timeout per test - fail fast instead of hanging!
  // If a test needs more time, it should be split into smaller tests
  timeout: 30 * 1000,

  // Assertions should also fail fast
  expect: {
    timeout: 5000
  },
  fullyParallel: false,

  /*
   * ONE WORKER, and the reason is the reader, not a library.
   *
   * This used to read "TEMPORARY: Single worker + rate limiting in
   * e2e.setup.ts to work around Noble.js listener leak". Every noun in that
   * sentence is gone: `noble` is not a dependency of this package, and
   * `tests/e2e/e2e.setup.ts` does not exist. It survived the Noble era as
   * scaffolding and read as a live constraint for as long as nobody checked.
   *
   * The setting is still right, for a reason that outlives any library: 11 of
   * these specs are tagged `@hardware` and reach ONE physical CS108 through one
   * bridge. Two workers would fight over the radio, and the loser's failure
   * would look like a device fault. A serial run is the price of a shared
   * reader.
   *
   * That also means the constraint is narrower than it looks: the non-hardware
   * specs have nothing to contend over. So CI, which only ever runs
   * `--grep-invert @hardware` (see lint-test in .github/workflows/lint.yml),
   * runs them on several workers. Specs that touch the backend sign up their
   * own user and org (fixtures/org.fixture.ts), so they share a backend and a
   * database but no rows; the rest keep their state in the browser. A new spec
   * that changes shared backend state would race under these workers: give it
   * its own org, or put it in a serial describe. `fullyParallel` stays false:
   * specs within a file still run in order, only files are spread across
   * workers.
   *
   * Anywhere else — a bench run, a local run, anything with the bridge — it is
   * one worker, because that is where the reader is. `USE_BRIDGE` set means
   * the bridge is in play even under CI=true, so it forces one worker too.
   */
  workers: process.env.CI && !process.env.USE_BRIDGE ? 3 : 1,

  /*
   * The `process.env.CI` branches below run in `lint-test`
   * (`.github/workflows/lint.yml`), which runs `--grep-invert @hardware`.
   * GitHub Actions sets CI=true, so there: retries are 2, the reporter is
   * `github`, and the webServer branch further down starts vite itself.
   *
   * Only the non-hardware half runs there. The @hardware specs need the one
   * bench reader and never run in CI, so a green `lint-test` says nothing
   * about them — run `pnpm test:e2e` on the bench for those.
   */
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  reporter: process.env.CI ? 'github' : 'list',
  use: {
    baseURL,
    trace: 'on-first-retry',
    screenshot: 'only-on-failure',
    video: 'retain-on-failure',
    ignoreHTTPSErrors: true,
    // CRITICAL: Always run headless - NO X WINDOWS ON THIS SYSTEM!
    headless: true
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        // globalSetup refuses production by this run's own environment. A dev server that
        // was already running can still point the app there, so the browser refuses it too.
        // The * covers a trailing dot.
        launchOptions: {
          args: [`--host-resolver-rules=${PROD_HOSTS.map((host) => `MAP ${host}* ^NOTFOUND`).join(', ')}`],
        },
      },
    },
  ],
  // When PLAYWRIGHT_BASE_URL is set, tests run against a remote deployment
  // and no local webServer is needed.
  webServer: isRemote ? undefined : (process.env.CI ? {
    // In CI, always start fresh server
    command: process.env.USE_BRIDGE ? 'pnpm dev:bridge' : 'pnpm vite',
    port: 5173,
    timeout: 30 * 1000,
    reuseExistingServer: false,
    stdout: 'pipe',
    stderr: 'pipe',
  } : {
    // In dev, expect server to be running
    command: 'echo "\n⚠️  No dev server running on port 5173!\n\nPlease start the appropriate server first:\n  - For bridge testing: pnpm dev:bridge\n  - For real device: pnpm dev\n" && exit 1',
    port: 5173,
    timeout: 5 * 1000,  // Fail fast with helpful message
    reuseExistingServer: true,  // Always reuse if available
    stdout: 'pipe',
    stderr: 'pipe',
  }),
});