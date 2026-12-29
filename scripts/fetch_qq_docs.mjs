#!/usr/bin/env node
/**
 * Tencent Docs (docs.qq.com) automation script for locating and exporting the latest
 * donation receipt spreadsheet ("打赏 链接小票单记录") as CSV into project .cache/qq-docs-csv/.
 * 腾讯文档（docs.qq.com）自动化脚本：自动复用登录态，查找最新的「打赏 链接小票单记录」表格，
 * 并导出为 CSV 保存到项目根目录 .cache/qq-docs-csv/，可直接衔接现有 make sup 流程。
 *
 * Usage / 用法:
 *   node scripts/fetch_qq_docs.mjs                   # Locate & export CSV (headed) / 查找并导出 CSV（有头模式，首次需扫码）
 *   node scripts/fetch_qq_docs.mjs --open-only       # Only locate & open the doc / 仅查找并打开最新文档
 *   node scripts/fetch_qq_docs.mjs --headless        # Run headless using saved login / 已登录后无头静默运行
 *   node scripts/fetch_qq_docs.mjs --keyword "xxx"   # Custom search keyword / 自定义搜索关键词
 *   node scripts/fetch_qq_docs.mjs --timeout 180000  # Login wait timeout in ms / 登录等待超时（毫秒）
 *   node scripts/fetch_qq_docs.mjs --help            # Show help / 显示帮助信息
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const BASE_DIR = path.resolve(__dirname, "..");

// Persistent browser profile stored under project .cache/ (ignored by .gitignore)
// 持久化浏览器配置目录，存放在项目根目录 .cache/ 下（已在 .gitignore 中忽略）
const PROFILE_DIR = path.join(BASE_DIR, ".cache", "qq-docs-profile");
const DOWNLOADS_DIR = path.join(BASE_DIR, ".cache", "qq-docs-csv");
const DOCS_DESKTOP_URL = "https://docs.qq.com/desktop";
const DEFAULT_KEYWORD = "链接小票单记录";
const DEFAULT_TITLE_PATTERN = /打赏.*链接小票单记录/;
const DEFAULT_LOGIN_TIMEOUT_MS = 180_000;
const MANUAL_EXPORT_TIMEOUT_MS = 120_000;

/**
 * Print bilingual CLI help message.
 * 打印中英文命令行帮助信息。
 */
function printHelp() {
  console.log(`
Tencent Docs Latest Donation CSV Fetcher / 腾讯文档最新打赏小票单导出脚本

Usage / 用法:
  node scripts/fetch_qq_docs.mjs [options]

Options / 选项:
  --open-only            Only locate and open the latest doc, do not export CSV.
                         仅查找并打开最新文档，不自动导出 CSV。
  --headless             Run in headless mode (requires an existing saved login).
                         使用无头模式运行（需先在有头模式下扫码登录一次）。
  --keyword <text>       Search keyword (default: "${DEFAULT_KEYWORD}").
                         搜索关键词（默认："${DEFAULT_KEYWORD}"）。
  --timeout <ms>         Login wait timeout in milliseconds (default: ${DEFAULT_LOGIN_TIMEOUT_MS}).
                         登录等待超时时间，单位毫秒（默认：${DEFAULT_LOGIN_TIMEOUT_MS}）。
  -h, --help             Show this help message and exit.
                         显示本帮助信息并退出。

Profile dir / 登录态目录:
  ${PROFILE_DIR}

Download dir / 下载目录:
  ${DOWNLOADS_DIR}
`);
}

/**
 * Parse command-line arguments.
 * 解析命令行参数。
 * @param {string[]} argv
 */
function parseArgs(argv) {
  const opts = {
    openOnly: false,
    headless: false,
    keyword: DEFAULT_KEYWORD,
    timeout: DEFAULT_LOGIN_TIMEOUT_MS,
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--open-only") {
      opts.openOnly = true;
    } else if (arg === "--headless") {
      opts.headless = true;
    } else if (arg === "-h" || arg === "--help") {
      opts.help = true;
    } else if (arg === "--keyword" && argv[i + 1]) {
      opts.keyword = argv[++i];
    } else if (arg.startsWith("--keyword=")) {
      opts.keyword = arg.slice("--keyword=".length);
    } else if (arg === "--timeout" && argv[i + 1]) {
      const val = Number(argv[++i]);
      if (!Number.isNaN(val) && val > 0) opts.timeout = val;
    } else if (arg.startsWith("--timeout=")) {
      const val = Number(arg.slice("--timeout=".length));
      if (!Number.isNaN(val) && val > 0) opts.timeout = val;
    }
  }
  return opts;
}

/**
 * Sleep helper.
 * 延迟等待辅助函数。
 * @param {number} ms
 */
function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Extract the cutoff timestamp from a document title like:
 * "打赏"链接小票单记录（截止2026-12-29 07:31）
 * 从文档标题中提取截止时间并转为毫秒时间戳，无法解析时返回 0。
 * @param {string} title
 * @returns {number}
 */
function extractCutoffTimestamp(title) {
  if (!title) return 0;
  // Support '-'/'/' date separators and ':'/'：'/space time separators
  // 兼容 -、/ 日期分隔符，以及 :、：、空格 时间分隔符
  const match = title.match(/截止\s*(\d{4})[-/](\d{1,2})[-/](\d{1,2})(?:\s+(\d{1,2})[:：\s](\d{1,2}))?/);
  if (!match) return 0;

  const year = Number(match[1]);
  const month = Number(match[2]) - 1;
  const day = Number(match[3]);
  const hour = match[4] ? Number(match[4]) : 0;
  const minute = match[5] ? Number(match[5]) : 0;
  const ts = new Date(year, month, day, hour, minute, 0, 0).getTime();
  return Number.isNaN(ts) ? 0 : ts;
}

/**
 * Build a normalized cutoff-date CSV filename like "2026-12-29_07-31.csv" from title or suggested filename.
 * 从文档标题或下载文件名中提取截止时间并格式化为 "YYYY-MM-DD_HH-mm.csv"，无法解析时返回 null。
 * @param {string} sourceText
 * @returns {string|null}
 */
function formatCutoffFilename(sourceText) {
  if (!sourceText) return null;
  const match = sourceText.match(/截止\s*(\d{4})[-/](\d{1,2})[-/](\d{1,2})(?:\s+(\d{1,2})[:：\s](\d{1,2}))?/);
  if (!match) return null;

  const year = match[1];
  const month = match[2].padStart(2, "0");
  const day = match[3].padStart(2, "0");
  if (match[4] && match[5]) {
    const hour = match[4].padStart(2, "0");
    const minute = match[5].padStart(2, "0");
    return `${year}-${month}-${day}_${hour}-${minute}.csv`;
  }
  return `${year}-${month}-${day}.csv`;
}

/**
 * Check whether the current browser context appears logged in to docs.qq.com.
 * 检测当前浏览器上下文是否已登录腾讯文档。
 * @param {import('playwright-core').Page} page
 * @param {import('playwright-core').BrowserContext} context
 * @returns {Promise<boolean>}
 */
async function isLoggedIn(page, context) {
  const url = page.url();
  if (!url.includes("docs.qq.com/desktop")) {
    return false;
  }

  // Check for known authentication cookies / 检查常见认证 Cookie 是否非空
  const cookies = await context.cookies("https://docs.qq.com");
  const authCookieNames = new Set(["uid_key", "TOK", "DOC_SID", "uid"]);
  const hasAuthCookie = cookies.some((c) => authCookieNames.has(c.name) && Boolean(c.value && c.value.trim()));
  if (!hasAuthCookie) {
    return false;
  }

  // Check whether a visible login iframe or overlay is blocking the desktop
  // 检查是否存在可见的登录 iframe（如 ptlogin / 微信扫码）
  const hasLoginFrame = await page
    .evaluate(() => {
      const iframes = Array.from(document.querySelectorAll("iframe"));
      return iframes.some((frame) => {
        const src = frame.getAttribute("src") || "";
        if (!/ptlogin|open\.weixin\.qq\.com|login/i.test(src)) return false;
        const rect = frame.getBoundingClientRect();
        return rect.width > 50 && rect.height > 50;
      });
    })
    .catch(() => false);

  return !hasLoginFrame;
}

/**
 * Navigate to docs.qq.com/desktop and ensure the user is logged in.
 * 打开腾讯文档工作台并确保已登录；若未登录则引导扫码等待。
 * @param {import('playwright-core').Page} page
 * @param {import('playwright-core').BrowserContext} context
 * @param {{ headless: boolean, timeout: number }} opts
 */
async function ensureLoggedIn(page, context, opts) {
  console.log(`🌐 正在打开腾讯文档工作台 / Opening: ${DOCS_DESKTOP_URL}`);
  await page.goto(DOCS_DESKTOP_URL, { waitUntil: "domcontentloaded" });
  await sleep(2500);

  if (await isLoggedIn(page, context)) {
    console.log("✅ 检测到已有登录态 / Existing login session detected.");
    return;
  }

  if (opts.headless) {
    throw new Error(
      "未检测到有效的腾讯文档登录态。请先去掉 --headless 参数运行一次，在浏览器中完成扫码登录。\n" +
        "No valid Tencent Docs login session found. Please run without --headless first to scan and sign in."
    );
  }

  console.log("🔑 未登录或登录已过期，请在弹出的 Chrome 窗口中使用微信/QQ 扫码登录...");
  console.log("   Not signed in. Please scan the QR code in Chrome (WeChat/QQ)...");

  // Best-effort click on landing page login button if present
  // 如果落地页存在明显的“登录”按钮，尝试辅助点击一次（失败忽略）
  try {
    const loginBtn = page.locator('button:has-text("立即登录"), button:has-text("登录"), a:has-text("立即登录"), a:has-text("登录")').first();
    if (await loginBtn.isVisible({ timeout: 2000 })) {
      await loginBtn.click().catch(() => {});
    }
  } catch {
    // Ignore if no login button is visible / 忽略找不到登录按钮的情况
  }

  const deadline = Date.now() + opts.timeout;
  while (Date.now() < deadline) {
    if (await isLoggedIn(page, context)) {
      console.log("✅ 登录成功，登录态已保存到本地配置目录 / Login succeeded and session saved.");
      return;
    }
    await sleep(1500);
  }

  throw new Error(
    `等待扫码登录超时（${opts.timeout}ms），请重试。\n` +
      `Timed out waiting for login (${opts.timeout}ms). Please try again.`
  );
}

/**
 * Scan visible DOM nodes on the current page for titles matching the target pattern.
 * 扫描当前页面上所有可见元素，提取标题匹配目标正则的候选项并按文本去重。
 * @param {import('playwright-core').Page} page
 * @param {RegExp} pattern
 * @returns {Promise<Array<{ title: string, timestamp: number, order: number, index: number }>>}
 */
async function scanMatchingDocs(page, pattern) {
  const source = pattern.source;
  const flags = pattern.flags;
  const rawItems = await page
    .evaluate(
      ({ src, flg }) => {
        const re = new RegExp(src, flg);
        const results = [];
        const all = Array.from(document.querySelectorAll("a, span, div, p, h1, h2, h3, h4, td, li"));

        for (let i = 0; i < all.length; i++) {
          const el = all[i];
          // Prefer leaf or compact title nodes to avoid grabbing whole row/container text
          // 优先取叶子节点或较短的标题节点，避免误命中整行或外层容器
          if (el.children.length > 2) continue;
          const text = (el.innerText || el.textContent || "").trim().replace(/\s+/g, " ");
          if (!text || text.length >= 200) continue;
          if (!re.test(text)) continue;

          const rect = el.getBoundingClientRect();
          if (rect.width === 0 || rect.height === 0) continue;

          // Mark element with a temporary attribute so Playwright can locate it reliably
          // 给命中节点打临时标记，便于后续稳定点击
          el.setAttribute("data-qq-doc-match-idx", String(i));
          results.push({ title: text, index: i, order: results.length });
        }
        return results;
      },
      { src: source, flg: flags }
    )
    .catch(() => []);

  // Deduplicate by normalized title, preserving the first occurrence order
  // 按标题文本去重，保留首次出现的顺序
  const seen = new Set();
  const deduped = [];
  for (const item of rawItems) {
    if (seen.has(item.title)) continue;
    seen.add(item.title);
    deduped.push({
      ...item,
      timestamp: extractCutoffTimestamp(item.title),
    });
  }

  return deduped;
}

/**
 * Find the latest matching document on the desktop (with search fallback) and open it.
 * 在工作台查找最新的匹配文档（默认列表未命中则尝试搜索框）并打开。
 * @param {import('playwright-core').Page} page
 * @param {import('playwright-core').BrowserContext} context
 * @param {string} keyword
 * @param {{ headless: boolean }} opts
 * @returns {Promise<import('playwright-core').Page>}
 */
async function findAndOpenLatestDoc(page, context, keyword, opts) {
  console.log(`🔎 正在查找匹配 "${DEFAULT_TITLE_PATTERN}" 的最新文档...`);
  let candidates = [];

  // Wait up to ~10s for the desktop list to finish rendering
  // 最多轮询等待约 10 秒，让工作台列表完成渲染
  for (let attempt = 0; attempt < 5; attempt++) {
    candidates = await scanMatchingDocs(page, DEFAULT_TITLE_PATTERN);
    if (candidates.length > 0) break;
    await sleep(2000);
  }

  // Fallback to searching by keyword if not found on the default desktop view
  // 若默认视图未找到，则尝试通过工作台搜索框搜索关键词
  if (candidates.length === 0) {
    console.log(`ℹ️  默认视图未直接命中，尝试搜索关键词 / Searching keyword: "${keyword}"`);
    const searchSelectors = [
      'input[placeholder*="搜索"]',
      'input[type="search"]',
      '[role="searchbox"]',
    ];
    for (const sel of searchSelectors) {
      const input = page.locator(sel).first();
      if (await input.isVisible({ timeout: 1500 }).catch(() => false)) {
        await input.click();
        await input.fill(keyword);
        await input.press("Enter");
        await sleep(3000);
        candidates = await scanMatchingDocs(page, DEFAULT_TITLE_PATTERN);
        break;
      }
    }
  }

  if (candidates.length === 0) {
    if (opts.headless) {
      throw new Error(
        `未在工作台或搜索结果中找到匹配 "${DEFAULT_TITLE_PATTERN}" 的文档。\n` +
          `No document matching "${DEFAULT_TITLE_PATTERN}" found.`
      );
    }

    console.log("⚠️  未自动匹配到目标文档，请在浏览器中手动打开目标表格（脚本将继续监听新标签页）...");
    console.log("   Could not auto-locate the document. Please open it manually in Chrome...");
    const manualPage = await context.waitForEvent("page", { timeout: MANUAL_EXPORT_TIMEOUT_MS });
    await manualPage.waitForLoadState("domcontentloaded").catch(() => {});
    return manualPage;
  }

  // Sort candidates by cutoff timestamp descending; tie-break by original DOM order
  // 按标题截止时间降序排列，时间相同或无法解析时保留 DOM 原始顺序
  candidates.sort((a, b) => {
    if (b.timestamp !== a.timestamp) return b.timestamp - a.timestamp;
    return a.order - b.order;
  });

  console.log(`📄 共找到 ${candidates.length} 个匹配文档 / Matched documents:`);
  candidates.forEach((item, idx) => {
    const marker = idx === 0 ? "👉 [最新 / LATEST]" : "   ";
    const timeStr = item.timestamp ? new Date(item.timestamp).toLocaleString("zh-CN", { hour12: false }) : "未解析时间 / no date";
    console.log(`  ${marker} ${item.title} (${timeStr})`);
  });

  const latest = candidates[0];
  const target = page.locator(`[data-qq-doc-match-idx="${latest.index}"]`).first();

  // Listen for a new tab while clicking; fallback to double-click if neither new tab nor navigation happens
  // 点击时监听新标签页；若既未开新标签页也未跳转，则补发双击
  const newPagePromise = context.waitForEvent("page", { timeout: 6000 }).catch(() => null);
  await target.click();
  let sheetPage = await newPagePromise;

  if (!sheetPage && !/docs\.qq\.com\/(sheet|doc)\//.test(page.url())) {
    const dblPagePromise = context.waitForEvent("page", { timeout: 6000 }).catch(() => null);
    await target.dblclick().catch(() => {});
    sheetPage = await dblPagePromise;
  }

  const finalPage = sheetPage || page;
  await finalPage.waitForLoadState("domcontentloaded").catch(() => {});
  console.log(`✅ 已打开文档 / Opened: ${finalPage.url()}`);
  return finalPage;
}

/**
 * Click the first visible locator from a list of candidate selectors.
 * 依次尝试多个候选选择器，点击首个可见元素。
 * @param {import('playwright-core').Page} page
 * @param {string[]} selectors
 * @param {number} timeout
 * @returns {Promise<boolean>}
 */
async function clickFirstVisible(page, selectors, timeout = 2000) {
  for (const sel of selectors) {
    const loc = page.locator(sel).first();
    if (await loc.isVisible({ timeout }).catch(() => false)) {
      await loc.click().catch(() => {});
      return true;
    }
  }
  return false;
}

/**
 * Persist a Playwright download to project .cache/qq-docs-csv/ named by cutoff timestamp.
 * 将 Playwright 下载文件显式保存到项目根目录 .cache/qq-docs-csv/，按截止时间命名（YYYY-MM-DD_HH-mm.csv）。
 * @param {import('playwright-core').Download} download
 * @param {string} [fallbackTitle]
 */
async function saveDownload(download, fallbackTitle = "") {
  fs.mkdirSync(DOWNLOADS_DIR, { recursive: true });
  const suggestedName = download.suggestedFilename() || "";
  const normalizedName = formatCutoffFilename(suggestedName) || formatCutoffFilename(fallbackTitle);
  const fileName = normalizedName || suggestedName || `qq_docs_export_${Date.now()}.csv`;
  const targetPath = path.join(DOWNLOADS_DIR, fileName);
  await download.saveAs(targetPath);
  const stat = fs.statSync(targetPath);
  console.log(`💾 导出完成 / Export saved: ${targetPath} (${stat.size} bytes)`);
  console.log("👉 现在可继续运行 `make sup` 或 `node scripts/process_support_csv.js` 处理最新数据。");
}

/**
 * Attempt to export the opened sheet as CSV, falling back to manual click in headed mode.
 * 尝试自动点击菜单导出为 CSV；若自动点击未命中，有头模式下提示手动点击并继续监听下载。
 * @param {import('playwright-core').Page} sheetPage
 * @param {{ headless: boolean }} opts
 */
async function exportSheetAsCsv(sheetPage, opts) {
  console.log("⏳ 等待表格工具栏加载 / Waiting for sheet toolbar...");
  await sheetPage.waitForLoadState("domcontentloaded").catch(() => {});
  // Wait for the top-right file menu button to mount / 等待右上角文件菜单按钮挂载
  await sheetPage
    .waitForSelector('#main-menu-file, .menu-button-file, [aria-label="file"]', { timeout: 15_000 })
    .catch(() => {});
  await sleep(1000);

  const downloadPromise = sheetPage.waitForEvent("download", { timeout: 30_000 }).catch(() => null);

  // Step 1: Open top-right menu button / 第一步：点击右上角菜单按钮 (#main-menu-file)
  const menuClicked = await clickFirstVisible(
    sheetPage,
    [
      "#main-menu-file",
      ".menu-button-file",
      '[aria-label="file"]',
      '[aria-label="菜单"]',
      '[title="菜单"]',
      'button:has-text("文件")',
    ],
    3000
  );

  if (menuClicked) {
    try {
      // Step 2: Hover "导出为" submenu to expand (do not click right after hover to avoid collapsing)
      // 第二步：悬停展开「导出为」二级菜单（不要立即 click，避免折叠已展开的子菜单）
      const exportSubmenu = sheetPage
        .locator('li.mainmenu-submenu-exportAs, li.dui-menu-submenu:has-text("导出为")')
        .or(sheetPage.getByText("导出为", { exact: true }))
        .first();
      await exportSubmenu.waitFor({ state: "visible", timeout: 5000 });
      await exportSubmenu.hover();

      // Step 3: Wait for and click "本地CSV文件 (.csv, 当前工作表)"
      // 第三步：等待并点击「本地CSV文件 (.csv, 当前工作表)」
      const csvItem = sheetPage
        .locator('li.mainmenu-item-export-csv, li.dui-menu-item:has-text("CSV")')
        .or(sheetPage.getByText(/本地\s*CSV|\.csv/i))
        .first();
      await csvItem.waitFor({ state: "visible", timeout: 5000 });
      await csvItem.click();
    } catch (err) {
      console.warn("⚠️  自动操作导出菜单出现异常 / Auto export menu step failed:", err?.message || err);
    }
  }

  const autoDownload = await downloadPromise;
  if (autoDownload) {
    const pageTitle = await sheetPage.title().catch(() => "");
    await saveDownload(autoDownload, pageTitle);
    return;
  }

  if (opts.headless) {
    const visibleButtons = await sheetPage
      .evaluate(() =>
        Array.from(document.querySelectorAll('button, [role="button"]'))
          .filter((el) => {
            const r = el.getBoundingClientRect();
            return r.width > 0 && r.height > 0;
          })
          .map((el) => (el.getAttribute("aria-label") || el.getAttribute("title") || el.innerText || "").trim())
          .filter(Boolean)
          .slice(0, 30)
      )
      .catch(() => []);
    console.error("🔎 当前页面 URL:", sheetPage.url());
    console.error("🔎 可见按钮文本片段 / Visible buttons:", visibleButtons.join(" | "));
    throw new Error(
      "自动导出 CSV 未触发下载，可能腾讯文档菜单结构有变化。请先去掉 --headless 手动测试并观察页面元素。\n" +
        "Auto CSV export did not trigger a download. Please run without --headless to inspect the menu."
    );
  }

  console.log("⚠️  自动点击导出菜单未触发下载 / Auto-export did not trigger a download.");
  console.log("   请在已打开的腾讯文档窗口中手动点击：菜单 → 导出为 → 本地 CSV 表格");
  console.log(`   脚本将在 ${MANUAL_EXPORT_TIMEOUT_MS / 1000}s 内自动捕获下载并保存到 ${DOWNLOADS_DIR} ...`);

  const manualDownload = await sheetPage.waitForEvent("download", { timeout: MANUAL_EXPORT_TIMEOUT_MS });
  const pageTitle = await sheetPage.title().catch(() => "");
  await saveDownload(manualDownload, pageTitle);
}

/**
 * Main entry point.
 * 主执行入口。
 */
async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help) {
    printHelp();
    return;
  }

  fs.mkdirSync(PROFILE_DIR, { recursive: true });
  console.log(`🗂️  持久化登录态目录 / Profile dir: ${PROFILE_DIR}`);

  const context = await chromium.launchPersistentContext(PROFILE_DIR, {
    channel: "chrome",
    headless: opts.headless,
    // Enable Chromium native sandbox to avoid the "--no-sandbox" warning banner
    // 启用 Chromium 原生沙箱，消除顶部 “--no-sandbox” 警告横幅
    chromiumSandbox: true,
    acceptDownloads: true,
    viewport: opts.headless ? { width: 1440, height: 900 } : null,
  });

  try {
    const page = context.pages()[0] || (await context.newPage());
    await ensureLoggedIn(page, context, opts);
    const sheetPage = await findAndOpenLatestDoc(page, context, opts.keyword, opts);

    if (opts.openOnly) {
      console.log("🟢 --open-only 模式：文档已打开，关闭浏览器窗口或按 Ctrl+C 退出。");
      await new Promise((resolve) => {
        context.on("close", resolve);
        process.once("SIGINT", resolve);
      });
      return;
    }

    await exportSheetAsCsv(sheetPage, opts);
  } finally {
    await context.close().catch(() => {});
  }
}

main().catch((err) => {
  console.error("❌ 执行失败 / Error:", err?.message || err);
  process.exit(1);
});
