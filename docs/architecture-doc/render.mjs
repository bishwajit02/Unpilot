// Renders unpilot-architecture.html to PDF with Playwright's Chromium.
//   node docs/architecture-doc/render.mjs
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { createRequire } from "node:module";

const here = dirname(fileURLToPath(import.meta.url));
// Playwright is a devDependency of apps/web.
const { chromium } = createRequire(join(here, "../../apps/web/package.json"))("@playwright/test");
const src = join(here, "unpilot-architecture.html");
const out = join(here, "..", "Unpilot-Architecture.pdf");

const browser = await chromium.launch();
const page = await browser.newPage();
await page.goto(pathToFileURL(src).href, { waitUntil: "load" });
await page.pdf({
  path: out,
  format: "A4",
  printBackground: true,
  preferCSSPageSize: true,
  displayHeaderFooter: true,
  headerTemplate: "<div></div>",
  footerTemplate: `<div style="width:100%;font:8px 'Segoe UI',sans-serif;color:#94a3b8;padding:0 16mm;display:flex;justify-content:space-between">
    <span>Unpilot · Architecture &amp; Project Breakdown</span>
    <span><span class="pageNumber"></span> / <span class="totalPages"></span></span></div>`,
});
await browser.close();
console.log("wrote", out);
