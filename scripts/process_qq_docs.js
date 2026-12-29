const fs = require('fs');
const path = require('path');
const os = require('os');

const cacheDir = path.join(__dirname, '..', '.cache', 'qq-docs-csv');
const downloadsDir = path.join(os.homedir(), 'Downloads');
const outputFile = path.join(__dirname, '..', '.cache', 'Support.csv');

/**
 * Find the latest matching source CSV across project .cache/qq-docs-csv/ and ~/Downloads.
 * 同时扫描项目根目录 .cache/qq-docs-csv/ 与 ~/Downloads，按修改时间返回最新的匹配 CSV 文件。
 * - .cache/qq-docs-csv/: supports "YYYY-MM-DD_HH-mm.csv" / "YYYY-MM-DD.csv" and original names.
 * - ~/Downloads/: keeps strict "/打赏.*链接小票单记录.*\.csv$/" matching to avoid unrelated CSVs.
 * @returns {string|null}
 */
function findLatestSourceFile() {
    const legacyPattern = /打赏.*链接小票单记录.*\.csv$/;
    const datePattern = /^\d{4}-\d{2}-\d{2}(?:_\d{2}-\d{2})?\.csv$/;
    const searchTargets = [
        { dir: cacheDir, match: (name) => datePattern.test(name) || legacyPattern.test(name) },
        { dir: downloadsDir, match: (name) => legacyPattern.test(name) }
    ];
    const matchedFiles = [];

    for (const { dir, match } of searchTargets) {
        if (!fs.existsSync(dir)) {
            continue;
        }
        const files = fs.readdirSync(dir);
        for (const f of files) {
            if (match(f)) {
                const filePath = path.join(dir, f);
                matchedFiles.push({
                    path: filePath,
                    mtime: fs.statSync(filePath).mtime
                });
            }
        }
    }

    matchedFiles.sort((a, b) => b.mtime - a.mtime);
    return matchedFiles.length > 0 ? matchedFiles[0].path : null;
}

function processCsv() {
    const inputFile = findLatestSourceFile();

    if (!inputFile) {
        console.error(`No matching source file found in ${cacheDir} or ${downloadsDir} (Keyword: "打赏" & "链接小票单记录")`);
        process.exit(1);
    }

    console.log(`Processing latest source file: ${inputFile}`);

    const content = fs.readFileSync(inputFile, 'utf8');
    const lines = content.split(/\r?\n/);

    // 真正的表头在第 8 行 (index 7)，数据从第 9 行 (index 8) 开始
    const dataLines = lines.slice(8).filter(line => line.trim() !== '');

    const dataRows = [];
    // Rolling 1-year cutoff from current time / 以当前时间往前推 1 个自然年作为滚动截止时间
    const oneYearAgo = new Date();
    oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
    let skippedOldCount = 0;

    dataLines.forEach(line => {
        const fields = parseCsvLine(line);
        if (fields.length >= 9) {
            const time = fields[0].trim();
            const recordDate = parseRecordDate(time);
            if (!recordDate || recordDate < oneYearAgo) {
                skippedOldCount++;
                return;
            }
            const item = fields[3].trim();
            const amountStr = fields[4].trim();
            const message = fields[6].trim();
            const name = fields[7].trim();

            // 处理金额：去掉 ¥，转为数字用于排序
            const amountValue = parseFloat(amountStr.replace(/[^\d.-]/g, '')) || 0;

            dataRows.push({
                time,
                item,
                amountVal: amountValue, // 用于排序
                amountStr: amountValue.toFixed(2), // 用于显示
                unit: '¥',
                message,
                name
            });
        }
    });

    // Sort by time descending (newest first); tie-break by amount descending
    // 排序逻辑：时间由新到旧（降序）；时间一致则金额由大到小（降序）
    dataRows.sort((a, b) => {
        const timeDiff = b.time.localeCompare(a.time);
        if (timeDiff !== 0) {
            return timeDiff;
        }
        return b.amountVal - a.amountVal;
    });

    // 构建输出内容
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
    fs.mkdirSync(path.dirname(outputFile), { recursive: true });
    fs.writeFileSync(outputFile, result.join('\n') + '\n', 'utf8');
    console.log(`Successfully processed and sorted ${dataRows.length} transactions (skipped ${skippedOldCount} older than 1 year). Saved to ${outputFile}`);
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

function formatCsvField(field) {
    if (!field) return '';
    if (typeof field !== 'string') field = String(field);
    field = field.trim();
    if (field.includes(',') || field.includes('"') || field.includes('\n')) {
        return `"${field.replace(/"/g, '""')}"`;
    }
    return field;
}

processCsv();
