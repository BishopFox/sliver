import { expect, test, type Page } from "@playwright/test";

test.use({
  baseURL: process.env.PLAYWRIGHT_BASE_URL || "http://localhost:3000",
  reducedMotion: "reduce",
});

const evaToggle = (page: Page) =>
  page.getByRole("button", { name: "EVA mode", exact: true });

test("EVA is the default and remembers the classic design and color preference", async ({
  page,
}) => {
  await page.goto("/");
  const player = page.locator("main .ap-player").first();
  const toggle = evaToggle(page);
  await expect(player).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator(".eva-emblem")).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator(".eu-shell")).toHaveCount(0);

  await page.getByRole("button", { name: "Switch to light mode" }).click();
  await expect(page.locator("html")).toHaveClass(/\blight\b/);
  await toggle.press("Space");
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator(".eu-shell")).toBeVisible();
  await expect(player).toBeVisible();

  await page.reload();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(player).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator(".eu-shell")).toHaveCount(0);
  await expect(page.locator("html")).toHaveClass(/\blight\b/);
  await expect(player).toBeVisible();

  await page.reload();
  await expect(player).toBeVisible();
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator("html")).toHaveClass(/\blight\b/);
});

test("documentation search stays in EVA mode @smoke", async ({ page }) => {
  await page.goto("/docs/");
  await expect(
    page.getByRole("listbox", { name: "Documentation" }),
  ).toBeVisible();
  await expect(evaToggle(page)).toHaveAttribute("aria-pressed", "true");
  const search = page.getByRole("searchbox", { name: "Search documentation" });
  await search.fill("Themes");
  await search.press("Enter");
  await expect(page).toHaveURL(/\/search\/?\?search=Themes$/);
  const result = page.getByRole("link", { name: "Themes", exact: true });
  await expect(result).toBeVisible();
  await expect(evaToggle(page)).toHaveAttribute("aria-pressed", "true");
  await result.click();
  await expect(page.locator(".markdown-body")).toBeVisible();
  await expect(page).toHaveURL(/\/docs\/?\?name=Themes$/);
});

test("mobile mode changes preserve Markdown deep links and fit the viewport", async ({
  page,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  const article = "/docs/?name=Themes#palette-structure";
  await page.goto(article);
  const heading = page.locator(".markdown-body #palette-structure");
  await expect(heading).toBeVisible();
  const toggle = evaToggle(page);
  for (const pressed of ["false", "true"]) {
    await expect(toggle).toBeInViewport();
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-pressed", pressed);
    await expect(page).toHaveURL(article);
    await expect(heading).toBeVisible();
    await expect(page.locator(".markdown-body pre").first()).toBeVisible();
    await expect
      .poll(() =>
        page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
      )
      .toBe(true);
  }
});

for (const width of [375, 1280]) {
  test(`EVA keeps the footer pinned while scrolling at ${width}px`, async ({
    page,
  }) => {
    const height = 800;
    await page.setViewportSize({ width, height });
    await page.goto("/docs/?name=Themes");
    const article = page.locator(".markdown-body");
    await expect(article).toBeVisible();
    await page.evaluate(() => document.fonts.ready);

    const footer = page.getByRole("contentinfo");
    await expect(footer).toHaveCSS("position", "fixed");
    const top = await footer.evaluate((el) => el.getBoundingClientRect().top);
    expect(
      await footer.evaluate((el) => el.getBoundingClientRect().bottom),
    ).toBe(height);
    if (width >= 1024) {
      const sidebar = page.locator(".sliver-sticky-sidebar");
      expect(
        await sidebar.evaluate((el) => el.getBoundingClientRect().bottom),
      ).toBeLessThanOrEqual(top);
    }

    await page.evaluate(() =>
      window.scrollTo(0, document.documentElement.scrollHeight),
    );
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
    expect(await footer.evaluate((el) => el.getBoundingClientRect().top)).toBe(
      top,
    );
    expect(
      await article.evaluate((el) => el.getBoundingClientRect().bottom),
    ).toBeLessThanOrEqual(top);
  });
}

test("EVA plays, pauses and switches recordings", async ({ page }) => {
  await page.goto("/");
  await page.locator("main .ap-player").first().waitFor();
  const consolePanel = page.locator("#console");
  const status = consolePanel.locator(".eu-sync-plate");
  await expect(status).toHaveText("Paused");
  await consolePanel.locator(".ap-overlay-start").click();
  await expect(status).toHaveText("Playing");
  await consolePanel.locator(".ap-player").hover();
  await consolePanel.locator(".ap-playback-button").click();
  await expect(status).toHaveText("Paused");
  const preview = page.getByRole("button", {
    name: "Preview Getting Started recording",
  });
  await preview.click();
  await expect(consolePanel.getByRole("heading")).toHaveText("Getting Started");
  await expect(consolePanel.locator(".ap-overlay-start")).toBeVisible();
  await preview.click();
  await expect(consolePanel.getByRole("heading")).toHaveText(
    "Operator console",
  );
});

test("recording subtitles are omitted on the landing page and retained in Markdown", async ({
  page,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.goto("/");
  const label = "macOS source build · v1.7.9 · 2026-12-16";
  await expect(page.getByText(label, { exact: true })).toHaveCount(0);
  await expect(page.getByText("Console · v1.7.9 · 2026-12-16", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Sliver v1.7.9 installation · recorded 2026-12-16", { exact: true })).toHaveCount(0);
  await evaToggle(page).click();
  await expect(evaToggle(page)).toHaveAttribute("aria-pressed", "false");
  await expect(page.getByText(label, { exact: true })).toHaveCount(0);
  await expect(page.getByText("Console · v1.7.9 · 2026-12-16", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Sliver v1.7.9 installation · recorded 2026-12-16", { exact: true })).toHaveCount(0);
  await page.goto("/docs/?name=Compile+from+Source");
  const captions = page.locator(".markdown-body figcaption");
  await expect(captions).toHaveText([
    label,
    "Sliver version unknown · 2024-05-02",
  ]);
  await evaToggle(page).click();
  await expect(captions.first()).toBeVisible();
  await expect(captions.last()).toBeVisible();
});

test("EVA guide backgrounds leave mobile links and previews usable", async ({
  page,
}) => {
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto("/");
  const guides = page.locator(".eva-guide");
  await expect(guides).toHaveCount(2);
  await expect(page.locator(".eva-guide-motion")).toBeHidden();

  for (const guide of await guides.all()) {
    await guide.scrollIntoViewIfNeeded();
    const backdrop = guide.locator(
      '.eva-guide-backdrop[inert][aria-hidden="true"]',
    );
    await expect(backdrop.locator(".ap-player")).toBeVisible();
    const link = guide.getByRole("link").filter({ hasText: /read guide/i });
    await link.click({ trial: true });
    const preview = guide.getByRole("button", { name: /preview/i });
    await preview.click();
    await expect(preview).toHaveAttribute("aria-pressed", "true");
    await expect(page.locator("#console .ap-overlay-start")).toBeVisible();
  }
});

test("guide animations pause and resume independently of the main player", async ({
  page,
}) => {
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.goto("/");
  const guides = page.locator(".eva-guides");
  await guides.scrollIntoViewIfNeeded();
  await expect(guides.locator(".ap-player")).toHaveCount(2);
  await guides.getByRole("button", { name: "Pause guide animations" }).click();
  await expect(page.locator("#console .eu-sync-plate")).toHaveText("Playing");
  await guides.getByRole("button", { name: "Resume guide animations" }).click();
  await expect(
    guides.getByRole("button", { name: "Pause guide animations" }),
  ).toBeVisible();
});

test("EVA mobile navigation opens tutorials and talks", async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto("/");
  await page.locator("main .ap-player").first().waitFor();
  await expect(page.locator(".eva-emblem")).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(
    360,
  );

  const menu = page.getByRole("button", { name: "Open menu" });
  const drawer = page.getByRole("navigation", { name: "Mobile navigation" });
  await menu.click();
  await drawer.getByRole("link", { name: "Tutorials" }).click();
  await expect(page.locator("#tutorials-mobile-selector")).toBeVisible();
  await expect(page.locator(".eva-topic").first()).toBeVisible();

  await menu.click();
  await drawer.getByRole("link", { name: "Talks" }).click();
  const section = page.getByRole("button", { name: /^Community/ });
  await section.click();
  await expect(section).toHaveAttribute("aria-expanded", "true");
  await evaToggle(page).click();
  await expect(section).toHaveAttribute("aria-expanded", "true");
});

test("the switch works even if storage writes fail", async ({ page }) => {
  await page.addInitScript(() => {
    Storage.prototype.setItem = () => {
      throw new DOMException("Storage full", "QuotaExceededError");
    };
  });
  await page.goto("/docs/");
  await expect(
    page.getByRole("listbox", { name: "Documentation" }),
  ).toBeVisible();
  const toggle = evaToggle(page);
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
});
