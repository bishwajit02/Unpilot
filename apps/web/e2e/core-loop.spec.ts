import { expect, test, type Page } from "@playwright/test";

// v0.1 exit criteria in one pass: sign in → create a C++ workspace from a
// template → edit → Run with stdin → test cases → compile error → terminal
// changes show up in the explorer → reload keeps the terminal.

const output = (page: Page) => page.locator(".xterm-rows").last();

async function waitConnected(page: Page) {
  await expect(page.getByText("Connected", { exact: true })).toBeVisible({ timeout: 60_000 });
}

test("core loop", async ({ page }) => {
  const name = `e2e-${Date.now()}`;
  await page.goto("/");

  // Sign in (dev login) if needed.
  const signIn = page.getByRole("button", { name: "Sign in (dev)" });
  if (await signIn.isVisible().catch(() => false)) {
    await page.getByPlaceholder("dev").fill("e2e");
    await signIn.click();
  }

  await page.getByRole("button", { name: /C\+\+ single-file/ }).click();
  await page.getByPlaceholder("cpp-practice").fill(name);
  await page.getByRole("button", { name: "Create & open" }).click();
  await waitConnected(page);

  // Template seeded and main.cpp auto-opened.
  await expect(page.locator(".monaco-editor .view-lines")).toContainText("int main()");
  await expect(page.getByText("tests", { exact: true })).toBeVisible();

  // Run with stdin from the Input panel.
  await page.getByRole("button", { name: "Output" }).click();
  await page.getByPlaceholder("stdin for the next run…").fill("4\n10 20 30 40\n");
  await page.getByRole("button", { name: /▶ Run/ }).click();
  await expect(output(page)).toContainText("● OK", { timeout: 60_000 });
  await expect(output(page)).toContainText("100");

  // Test-case runner over tests/1.in + tests/2.in.
  await page.getByRole("button", { name: "✓ Tests" }).click();
  await expect(page.getByText("2/2 passed")).toBeVisible();

  // Introduce a compile error by typing in the editor; Run reports CE and the
  // compiler location is shown.
  await page.locator(".monaco-editor .view-lines").click();
  await page.keyboard.press("Control+End");
  await page.keyboard.type("\nint broken = ;");
  await page.keyboard.press("Control+Enter");
  await expect(output(page)).toContainText("Compilation error", { timeout: 60_000 });
  await expect(output(page)).toContainText("main.cpp:");

  // Delete the bad line again and confirm the run is OK; Run must flush the
  // pending autosave first.
  await page.locator(".monaco-editor .view-lines").click();
  await page.keyboard.press("Control+End");
  await page.keyboard.press("Shift+Home");
  await page.keyboard.press("Backspace");
  await page.keyboard.press("Backspace");
  await page.keyboard.press("Control+Enter");
  await expect(output(page)).toContainText("● OK", { timeout: 60_000 });

  // Terminal: a file created from the shell appears in the explorer (fs watch).
  await page.getByRole("button", { name: "Terminal", exact: true }).click();
  const term = page.locator(".xterm-helper-textarea").first();
  await term.focus();
  await page.keyboard.type("echo from-the-terminal > made-in-shell.txt\n");
  await expect(page.getByText("made-in-shell.txt")).toBeVisible();

  // Reload: the session reconnects and the terminal re-attaches to the same PTY.
  await page.reload();
  await waitConnected(page);
  await page.getByRole("button", { name: "Terminal", exact: true }).click();
  await page.locator(".xterm-helper-textarea").first().focus();
  await page.keyboard.type("echo still-$((6*7)) > reattached.txt; history | tail -3 > hist.txt\n");
  await expect(page.getByText("reattached.txt")).toBeVisible();
  // The shell kept its history across the reload, proving it is the same PTY.
  await page.getByText("hist.txt").click();
  await expect(page.locator(".monaco-editor .view-lines")).toContainText("made-in-shell.txt");

  await page.screenshot({ path: process.env.PW_SCREENSHOT ?? "test-results/core-loop.png" });

  // Clean up: deleting the workspace also stops its sandbox and removes its volumes.
  const id = new URL(page.url()).hash.match(/\/w\/([\w-]+)/)?.[1];
  if (id) {
    const res = await page.request.delete(`/api/workspaces/${id}`, { headers: { Origin: new URL(page.url()).origin } });
    expect(res.status()).toBe(204);
  }
});
