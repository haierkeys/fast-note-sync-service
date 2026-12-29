/**
 * Ko-fi 订单数据提取与处理脚本
 *
 * 脚本说明：
 * 该脚本通过 Ko-fi 的 API 自动下载所有交易历史记录的 CSV 数据，
 * 提取、清洗和格式化所需的核心字段（收款时间、收款项、金额、单位、留言、昵称），
 * 并最终按时间降序、金额降序的规则（仅保留滚动近 1 年内的数据）生成一个新的 CSV 文件 (.cache/Support_kofi.csv)。
 *
 * 运行前提：
 * 1. 登录 Ko-fi 网页端 (https://ko-fi.com/)
 * 2. 按 F12 打开浏览器开发者工具，切换到 "网络" (Network) 面板
 * 3. 刷新页面，点击任意一个请求（如对 ko-fi.com 的文档或接口请求）
 * 4. 在 "请求标头" (Request Headers) 中找到 `cookie` 字段并复制其完整的字符串值
 *    完整的 Cookie 必须包含以下关键鉴权字段：
 *    - `.AspNet.ApplicationCookie`: 核心登录凭证（最重要）
 *    - `ASP.NET_SessionId`: 会话标识
 *    - `ARRAffinity`: 服务器节点关联
 * 5. 在项目根目录的 `.env` 文件中配置 `KOFI_COOKIE` 变量，或直接通过系统环境变量传入。
 *    示例：
 *    KOFI_COOKIE="ARRAffinity=xxxxxxxx; ASP.NET_SessionId=yyyyyyyy; .AspNet.ApplicationCookie=zzzzzzzz;"
 *
 * 使用方式 / Usage:
 * node scripts/process_kofi.js          # 默认模式：强制要求 KOFI_COOKIE，在线拉取并保存原始 CSV 至 .cache/kofi-csv/Support_kofi_Raw.csv
 * node scripts/process_kofi.js --local  # 本地模式：跳过 Cookie 检查，直接读取 .cache/kofi-csv/Support_kofi_Raw.csv
 *
 * 本地备用方案 / Local fallback:
 * 如果由于 Cloudflare 403 限制导致自动下载失败，您可以手动从 Ko-fi 页面下载交易记录 CSV，
 * 命名为 `Support_kofi_Raw.csv` 并放置到 `.cache/kofi-csv/` 目录下，再运行 `node scripts/process_kofi.js --local`。
 */
const fs = require('fs');
const path = require('path');
const https = require('https');

const ENV_FILE = path.join(__dirname, '..', '.env');
const OUTPUT_FILE = path.join(__dirname, '..', '.cache', 'Support_kofi.csv');
const RAW_FILE = path.join(__dirname, '..', '.cache', 'kofi-csv', 'Support_kofi_Raw.csv');

const KOFI_URL = "https://ko-fi.com/api/transactions/download-csv?selectedMonth=All&transactionType=all&purchaseSource=undefined&searchKey=";

/**
 * 获取 Ko-fi 的身份验证 Cookie
 * 优先从系统环境变量获取，如果不存在，则尝试读取项目根目录的 .env 文件
 */
async function getKofiCookie() {
    if (process.env.KOFI_COOKIE) {
        return process.env.KOFI_COOKIE;
    }
    if (fs.existsSync(ENV_FILE)) {
        const content = fs.readFileSync(ENV_FILE, 'utf8');
        const match = content.match(/^KOFI_COOKIE=(.*)$/m);
        if (match) {
            let cookie = match[1].trim();
            // 去除可能存在的引号
            if ((cookie.startsWith('"') && cookie.endsWith('"')) || (cookie.startsWith("'") && cookie.endsWith("'"))) {
                cookie = cookie.slice(1, -1);
            }
            return cookie;
        }
    }
    return null;
}

/**
 * 解析单行 CSV 文本，能够正确处理包含在引号内部的逗号等特殊情况
 * @param {string} line - CSV 单行字符串
 * @returns {Array<string>} - 解析后的字段数组
 */
function parseCsvLine(line) {
    const fields = [];
    let currentField = '';
    let inQuotes = false;
    for (let i = 0; i < line.length; i++) {
        const char = line[i];
        if (char === '"') {
            inQuotes = !inQuotes;
        } else if (char === ',' && !inQuotes) {
            fields.push(currentField);
            currentField = '';
        } else {
            currentField += char;
        }
    }
    fields.push(currentField);
    return fields;
}

/**
 * 格式化 CSV 字段输出，处理字段中可能包含的逗号、双引号或换行符，
 * 使用双引号包裹以防破坏 CSV 结构（符合 RFC 4180 规范）
 * @param {any} field - 待格式化的字段值
 * @returns {string} - 格式化且安全转义的字符串
 */
function formatCsvField(field) {
    if (field === null || field === undefined) return '';
    if (typeof field !== 'string') field = String(field);
    field = field.trim();
    if (field.includes(',') || field.includes('"') || field.includes('\n')) {
        return `"${field.replace(/"/g, '""')}"`;
    }
    return field;
}

/**
 * 将 Ko-fi 原始时间格式 (如 MM/DD/YYYY HH:mm) 标准化为 YYYY/MM/DD HH:mm:ss
 * @param {string} dateStr - 原始时间字符串
 * @returns {string} - 标准化后的时间字符串
 */
function formatKofiDate(dateStr) {
    if (!dateStr) return '';
    const parts = dateStr.split(/[\/\s-:]/);
    if (parts.length >= 5) {
        let year, month, day, hour, minute, second = '00';
        if (parts[2] && parts[2].length === 4) {
            // MM/DD/YYYY
            year = parts[2];
            month = parts[0].padStart(2, '0');
            day = parts[1].padStart(2, '0');
        } else if (parts[0] && parts[0].length === 4) {
            // YYYY-MM-DD or YYYY/MM/DD
            year = parts[0];
            month = parts[1].padStart(2, '0');
            day = parts[2].padStart(2, '0');
        } else {
            const d = new Date(dateStr);
            if (!isNaN(d.getTime())) {
                const y = d.getFullYear();
                const m = String(d.getMonth() + 1).padStart(2, '0');
                const dayStr = String(d.getDate()).padStart(2, '0');
                const h = String(d.getHours()).padStart(2, '0');
                const min = String(d.getMinutes()).padStart(2, '0');
                const s = String(d.getSeconds()).padStart(2, '0');
                return `${y}/${m}/${dayStr} ${h}:${min}:${s}`;
            }
            return dateStr;
        }

        hour = parts[3].padStart(2, '0');
        minute = parts[4].padStart(2, '0');
        if (parts[5]) {
            second = parts[5].padStart(2, '0');
        }
        return `${year}/${month}/${day} ${hour}:${minute}:${second}`;
    }
    
    const d = new Date(dateStr);
    if (!isNaN(d.getTime())) {
        const y = d.getFullYear();
        const m = String(d.getMonth() + 1).padStart(2, '0');
        const dayStr = String(d.getDate()).padStart(2, '0');
        const h = String(d.getHours()).padStart(2, '0');
        const min = String(d.getMinutes()).padStart(2, '0');
        const s = String(d.getSeconds()).padStart(2, '0');
        return `${y}/${m}/${dayStr} ${h}:${min}:${s}`;
    }
    return dateStr;
}

/**
 * Parse a "YYYY/MM/DD HH:mm:ss" (or hyphen-separated) timestamp as local Date.
 * 解析 "YYYY/MM/DD HH:mm:ss"（兼容短横线分隔）时间字符串为本地 Date 对象，失败返回 null。
 * @param {string} dateStr
 * @returns {Date|null}
 */
function parseRecordDate(dateStr) {
    if (!dateStr) return null;
    const m = dateStr.trim().match(/^(\d{4})[/-](\d{1,2})[/-](\d{1,2})(?:\s+(\d{1,2}):(\d{1,2})(?::(\d{1,2}))?)?$/);
    if (!m) return null;
    const date = new Date(
        Number(m[1]),
        Number(m[2]) - 1,
        Number(m[3]),
        m[4] ? Number(m[4]) : 0,
        m[5] ? Number(m[5]) : 0,
        m[6] ? Number(m[6]) : 0
    );
    return isNaN(date.getTime()) ? null : date;
}


/**
 * 发起 HTTPS 请求获取 Ko-fi 历史订单的原始 CSV 数据
 * 采用 got-scraping 库自动模拟真实浏览器 (Chrome/macOS) 的 TLS/HTTP2 指纹，绕过 Cloudflare WAF 拦截
 * @param {string} cookie - 身份验证 Cookie
 * @returns {Promise<string>} - 返回包含所有交易记录的 CSV 文本数据
 */
async function fetchKofiCsv(cookie) {
    console.log("Fetching Ko-fi CSV data via got-scraping...");

    const { gotScraping } = await import('got-scraping');

    const response = await gotScraping({
        url: KOFI_URL,
        method: 'GET',
        headers: {
            'cookie': cookie,
            'accept': 'text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7',
            'accept-language': 'zh-CN,zh;q=0.9,en;q=0.8',
            'cache-control': 'no-cache',
            'pragma': 'no-cache',
            'upgrade-insecure-requests': '1'
        },
        headerGeneratorOptions: {
            browsers: [
                {
                    name: 'chrome',
                    minVersion: 120
                }
            ],
            devices: ['desktop'],
            operatingSystems: ['macos']
        }
    });

    if (response.statusCode !== 200) {
        throw new Error(`Failed to fetch, status code: ${response.statusCode}`);
    }

    // Detect login redirect when KOFI_COOKIE has expired
    // 检测是否因 KOFI_COOKIE 失效被重定向至 Ko-fi 登录页
    if (/\/account\/login/i.test(response.url || '')) {
        throw new Error(`KOFI_COOKIE appears invalid or expired (redirected to login page: ${response.url}). / KOFI_COOKIE 可能已失效，请求被重定向至登录页。`);
    }

    // Reject HTML or JSON error responses before treating the body as CSV
    // 拦截 HTML / JSON 错误响应，避免将非 CSV 内容当作交易数据
    const contentType = String(response.headers?.['content-type'] || '').toLowerCase();
    if (contentType.includes('text/html') || contentType.includes('application/json')) {
        throw new Error(`Unexpected response Content-Type "${contentType}" (expected CSV; KOFI_COOKIE may be expired). / 响应类型为 "${contentType}"，不是合法 CSV（KOFI_COOKIE 可能已失效）。`);
    }

    return response.body;
}

/**
 * Validate that downloaded or local Ko-fi CSV content is structurally valid.
 * 校验下载或本地读取的 Ko-fi CSV 内容是否合法，防止 Cookie 失效时用错误页面覆盖已有文件。
 * @param {string} csvData
 * @returns {{ valid: boolean, reason?: string }}
 */
function validateKofiCsv(csvData) {
    if (!csvData || typeof csvData !== 'string') {
        return { valid: false, reason: '内容为空或不是字符串 / Content is empty or not a string.' };
    }

    const cleaned = csvData.replace(/^\uFEFF/, '').trim();
    if (!cleaned) {
        return { valid: false, reason: 'CSV 内容为空 / CSV content is empty.' };
    }

    if (/^(<!doctype|<html|<head|<body|<script|\{)/i.test(cleaned)) {
        return {
            valid: false,
            reason: '返回内容为 HTML/JSON 而非 CSV（KOFI_COOKIE 可能已失效）/ Response is HTML/JSON instead of CSV (KOFI_COOKIE may be expired).'
        };
    }

    const lines = cleaned.split(/\r?\n/).filter(line => line.trim() !== '');
    if (lines.length < 2) {
        return {
            valid: false,
            reason: 'CSV 仅包含表头或为空，未包含交易数据行 / CSV contains no data rows.'
        };
    }

    const headers = parseCsvLine(lines[0]).map(h => h.replace(/^\uFEFF/, '').trim().toLowerCase());
    if (headers.length < 4) {
        return {
            valid: false,
            reason: `CSV 表头列数异常（${headers.length} 列）/ Unexpected CSV header column count (${headers.length}).`
        };
    }

    const idxDate = headers.findIndex(h => h.includes('date'));
    const idxAmount = headers.findIndex(h => h === 'amount' || h === 'received' || h === 'given');
    const idxCurrency = headers.findIndex(h => h === 'currency');
    const missing = [];
    if (idxDate < 0) missing.push('date');
    if (idxAmount < 0) missing.push('amount/received/given');
    if (idxCurrency < 0) missing.push('currency');
    if (missing.length > 0) {
        return {
            valid: false,
            reason: `CSV 表头缺少必要列: ${missing.join(', ')} / Missing required CSV columns: ${missing.join(', ')}.`
        };
    }

    const firstFields = parseCsvLine(lines[1]);
    if (firstFields.length < headers.length) {
        return {
            valid: false,
            reason: `首条数据行列数 (${firstFields.length}) 少于表头列数 (${headers.length}) / First data row has fewer columns than header.`
        };
    }

    const firstDateStr = formatKofiDate((firstFields[idxDate] || '').trim());
    if (!parseRecordDate(firstDateStr)) {
        return {
            valid: false,
            reason: `首条数据行时间字段无法解析: "${firstFields[idxDate]}" / Invalid date in first data row: "${firstFields[idxDate]}".`
        };
    }

    return { valid: true };
}

/**
 * Main execution flow / 主执行流程
 * 1. 默认模式强制要求配置 KOFI_COOKIE，通过 API 拉取并校验 CSV 合法后覆盖保存至 .cache/kofi-csv/Support_kofi_Raw.csv
 *    Default mode requires KOFI_COOKIE, fetches via API, validates CSV, and saves raw CSV to .cache/kofi-csv/Support_kofi_Raw.csv.
 * 2. 仅在传入 `--local` 时跳过 Cookie 检查，直接读取并校验本地原始文件 .cache/kofi-csv/Support_kofi_Raw.csv
 *    Only when `--local` is passed, skips cookie check and reads/validates .cache/kofi-csv/Support_kofi_Raw.csv directly.
 * 3. 动态识别表头索引，提取目标字段并进行数据清洗与标准化处理（仅保留滚动近 1 年内的数据）
 * 4. 排序数据：优先按时间降序（最新在前），时间相同时按赞助金额降序
 * 5. 将处理后的结果覆盖写入目标文件 .cache/Support_kofi.csv
 */
async function main() {
    let csvData = '';
    const useLocal = process.argv.includes('--local');

    if (useLocal) {
        if (!fs.existsSync(RAW_FILE)) {
            console.error(`Error: Local raw CSV file not found: ${RAW_FILE}`);
            console.error(`请先将手动下载的原始 CSV 放到: ${RAW_FILE}，或去掉 --local 并配置 KOFI_COOKIE。`);
            process.exit(1);
        }
        console.log(`Using local raw CSV file: ${RAW_FILE}...`);
        try {
            csvData = fs.readFileSync(RAW_FILE, 'utf8');
        } catch (err) {
            console.error(`Error reading local file ${RAW_FILE}:`, err);
            process.exit(1);
        }

        const validation = validateKofiCsv(csvData);
        if (!validation.valid) {
            console.error(`Error: Local Ko-fi CSV is invalid: ${validation.reason}`);
            console.error(`未覆盖现有 ${OUTPUT_FILE}，请检查 ${RAW_FILE}。`);
            process.exit(1);
        }
    } else {
        const cookie = await getKofiCookie();
        if (!cookie) {
            console.error("Error: KOFI_COOKIE is required. / 错误：必须配置 KOFI_COOKIE。");
            console.error(`Please provide KOFI_COOKIE via environment variable or add it to: ${ENV_FILE}`);
            console.error(`如确实需要使用本地原始 CSV，请将其保存为 ${RAW_FILE} 后显式运行: node scripts/process_kofi.js --local`);
            process.exit(1);
        }

        console.log("Loaded KOFI_COOKIE:", cookie);

        try {
            csvData = await fetchKofiCsv(cookie);
        } catch (err) {
            console.error("Error processing Ko-fi data:", err);
            console.error("\n==========================================================================");
            console.error("💡 提示 (KOFI_COOKIE 失效或 Cloudflare WAF 拦截 403):");
            console.error("1. 如果提示重定向登录页 / 非 CSV / Cookie 失效，请重新登录 Ko-fi 并更新 .env 中的 KOFI_COOKIE。");
            console.error("2. 如遇 Cloudflare 403 拦截，可手动下载交易 CSV 重命名为 Support_kofi_Raw.csv，");
            console.error(`   保存至 ${RAW_FILE}，然后显式执行: node scripts/process_kofi.js --local`);
            console.error("==========================================================================\n");
            process.exit(1);
        }

        // Validate downloaded CSV before overwriting RAW_FILE or OUTPUT_FILE
        // 写入 RAW_FILE 和 OUTPUT_FILE 之前先校验 CSV 合法性，防止坏数据覆盖已有文件
        const validation = validateKofiCsv(csvData);
        if (!validation.valid) {
            console.error(`Error: Downloaded Ko-fi CSV is invalid: ${validation.reason}`);
            console.error("请重新登录 Ko-fi 并更新 .env 中的 KOFI_COOKIE。");
            console.error(`已保留现有文件，未覆盖 ${RAW_FILE} 和 ${OUTPUT_FILE}。`);
            process.exit(1);
        }

        // Save raw CSV to .cache/kofi-csv/Support_kofi_Raw.csv / 保存原始 CSV 到 .cache/kofi-csv/Support_kofi_Raw.csv
        fs.mkdirSync(path.dirname(RAW_FILE), { recursive: true });
        fs.writeFileSync(RAW_FILE, csvData, 'utf8');
        console.log(`Saved raw CSV to ${RAW_FILE}`);
    }

    try {
        const lines = csvData.split(/\r?\n/).filter(line => line.trim() !== '');

        if (lines.length < 2) {
            console.warn("Downloaded or local CSV is empty or only contains headers.");
            return;
        }

        // The first line should be the header
        const headers = parseCsvLine(lines[0]).map(h => h.trim().toLowerCase());

        // Find column indexes
        const idxDate = headers.findIndex(h => h.includes('date'));
        const idxName = headers.findIndex(h => h === 'name' || h.includes('supporter') || h === 'from');
        const idxMessage = headers.findIndex(h => h === 'message');
        const idxAmount = headers.findIndex(h => h === 'amount' || h === 'received' || h === 'given');
        const idxCurrency = headers.findIndex(h => h === 'currency');
        const idxType = headers.findIndex(h => h === 'type' || h.includes('transaction type') || h.includes('transactiontype') || h === 'item');

        // Process data
        const dataRows = [];
        // Rolling 1-year cutoff from current time / 以当前时间往前推 1 个自然年作为滚动截止时间
        const oneYearAgo = new Date();
        oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
        let skippedOldCount = 0;

        for (let i = 1; i < lines.length; i++) {
            const fields = parseCsvLine(lines[i]);
            if (fields.length < headers.length) continue;

            const rawTime = idxDate >= 0 ? fields[idxDate].trim() : '';
            const time = formatKofiDate(rawTime);
            const name = idxName >= 0 ? fields[idxName].trim() : '';
            const message = idxMessage >= 0 ? fields[idxMessage].trim() : '';
            const amountStr = idxAmount >= 0 ? fields[idxAmount].trim() : '0';
            const unit = idxCurrency >= 0 ? fields[idxCurrency].trim() : '';
            let item = idxType >= 0 ? fields[idxType].trim() : 'Coffee';

            // Format amount
            const amountValue = parseFloat(amountStr.replace(/[^\d.-]/g, '')) || 0;
            if (amountValue <= 0) continue; // Skip 0 amounts if any

            // Filter out records older than 1 year (rolling window)
            // 过滤超过 1 年（滚动窗口）的历史记录
            const recordDate = parseRecordDate(time);
            if (!recordDate || recordDate < oneYearAgo) {
                skippedOldCount++;
                continue;
            }

            // Standardize item types to some extent if needed, or leave as is
            if (!item) item = 'Coffee';

            dataRows.push({
                time,
                item,
                amountVal: amountValue,
                amountStr: amountValue.toFixed(2),
                unit,
                message,
                name
            });
        }

        // Sort by time descending (newest first); tie-break by amount descending
        // 排序逻辑：时间由新到旧（降序）；时间一致则金额由大到小（降序）
        dataRows.sort((a, b) => {
            const timeDiff = b.time.localeCompare(a.time);
            if (timeDiff !== 0) {
                return timeDiff;
            }
            return b.amountVal - a.amountVal;
        });

        // Output format: 收款时间,收款项,金额,单位,留言,昵称
        const result = [];
        result.push('收款时间,收款项,金额,单位,留言,昵称');

        dataRows.forEach(row => {
            const rowStr = [
                formatCsvField(row.time),
                formatCsvField(row.item),
                formatCsvField(row.amountStr),
                formatCsvField(row.unit),
                formatCsvField(row.message),
                formatCsvField(row.name)
            ].join(',');
            result.push(rowStr);
        });

        // Ensure output directory exists before writing / 写入前确保输出目录存在
        fs.mkdirSync(path.dirname(OUTPUT_FILE), { recursive: true });
        fs.writeFileSync(OUTPUT_FILE, result.join('\n') + '\n', 'utf8');
        console.log(`Successfully processed ${dataRows.length} transactions (skipped ${skippedOldCount} older than 1 year).`);
        console.log(`Saved to ${OUTPUT_FILE}`);

    } catch (err) {
        console.error("Error processing Ko-fi data:", err);
    }
}

if (require.main === module) {
    main();
}

module.exports = { validateKofiCsv };
