import { expect, test } from "@playwright/test";

test.use({
  baseURL: process.env.PLAYWRIGHT_BASE_URL || "http://localhost:3000",
  reducedMotion: "reduce",
});

for (const [name, count] of [
  ["External Builders", 1],
  ["Wireguard C2", 2],
  ["mTLS C2", 1],
] as const) {
  test(`${name} diagrams fit the article when resized`, async ({ page }) => {
    await page.goto(`/docs/?name=${encodeURIComponent(name)}`);
    const diagrams = page.locator('.markdown-body svg[id^="sliver-mermaid-"]');
    await expect(diagrams).toHaveCount(count);

    for (const width of [1600, 375, 1024]) {
      await page.setViewportSize({ width, height: 900 });
      const pageOverflow = await page.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      );
      expect(pageOverflow).toBeLessThanOrEqual(0);
      for (const diagram of await diagrams.all()) {
        await expect(diagram).toBeVisible();
        const { offset, overflow, distortion } = await diagram.evaluate((el) => {
          const svg = el as SVGSVGElement;
          const viewBox = svg.viewBox.baseVal;
          const rendered = svg.getBoundingClientRect();
          const article = svg.closest(".markdown-body")!.getBoundingClientRect();
          const expectedHeight = (rendered.width * viewBox.height) / viewBox.width;
          return {
            offset: rendered.x + rendered.width / 2 - (article.x + article.width / 2),
            overflow: rendered.width - article.width,
            distortion: rendered.height - expectedHeight,
          };
        });
        expect(Math.abs(offset)).toBeLessThan(1);
        expect(overflow).toBeLessThanOrEqual(1);
        expect(Math.abs(distortion)).toBeLessThan(1);
      }
    }
  });
}

test("classic mobile diagrams expand independently and fit again", async ({
  page,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await page.addInitScript(() => localStorage.setItem("sliver-docs-eva", "off"));
  await page.goto("/docs/?name=Wireguard%20C2");
  const diagrams = page.locator('.markdown-body svg[id^="sliver-mermaid-"]');
  await expect(diagrams).toHaveCount(2);
  const widths = () =>
    diagrams.evaluateAll((nodes) =>
      nodes.map((el) => el.getBoundingClientRect().width),
    );
  const initial = await widths();
  await page.getByRole("button", { name: "Enlarge diagram" }).first().click();
  const enlarged = await widths();
  expect(enlarged[0]).toBeGreaterThan(initial[0]);
  expect(enlarged[1]).toBe(initial[1]);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);
  await page.getByRole("button", { name: "Fit to width" }).click();
  expect(await widths()).toEqual(initial);
});
