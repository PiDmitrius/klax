import { defineConfig } from "@playwright/test";

// A test marked @alone measures frames, so it runs without neighbours. run.sh starts two passes: PASS is "rest" or "alone",
// without it the tests are only listed.
const { PASS } = process.env, alone = PASS === "alone";

export default defineConfig({
  testDir: ".",
  testMatch: "*.spec.js",
  outputDir: "/out/" + PASS,
  reporter: "list",
  timeout: 120000,
  fullyParallel: true,
  workers: alone ? 1 : 3, // with more pages at a time WebKit draws no frames for long
  retries: 2, // a neighbour on the machine takes frames away now and then
  ...PASS && { [alone ? "grep" : "grepInvert"]: /@alone/ },
  projects: [
    // Text in motion is drawn as text at rest.
    { name: "chromium", use: { browserName: "chromium", launchOptions: { args: ["--disable-lcd-text", "--font-render-hinting=none"] } } },
    { name: "webkit", use: { browserName: "webkit" } },
  ],
});
