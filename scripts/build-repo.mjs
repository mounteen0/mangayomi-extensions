// Build root index.json and repo.json from extensions/{manga,anime,novel}/*.js and icon/*.png
// Supports both formatted JSON mangayomiSources and minified `const mangayomiSources=[{...}],OTHER=...` files.
import { readFile, readdir, writeFile, access } from "node:fs/promises";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const rootDir = fileURLToPath(new URL("../", import.meta.url));
const [
    base = "https://raw.githubusercontent.com/mounteen0/mangayomi-personalization/main",
    name = "Mounteen Mangayomi Personalization"
] = process.argv.slice(2);

function httpUrl(value) {
    const u = new URL(value);
    if (!["http:", "https:"].includes(u.protocol) || u.username || u.password) {
        throw new Error(`Expected an HTTP(S) URL without credentials: ${value}`);
    }
    return u;
}

async function fileExists(p) {
    try {
        await access(p);
        return true;
    } catch {
        return false;
    }
}

function extractMangayomiSourcesLiteral(code, file) {
    const start = /\b(?:const|let|var)\s+mangayomiSources\s*=\s*\[/.exec(code);
    if (!start) throw new Error(`${file}: expected mangayomiSources = [...]`);
    const offset = start.index + start[0].lastIndexOf("[");
    let depth = 0, quote = "", escaped = false;
    for (let i = offset; i < code.length; i++) {
        const c = code[i];
        if (quote) {
            if (escaped) escaped = false;
            else if (c === "\\") escaped = true;
            else if (c === quote) quote = "";
        } else if (c === '"' || c === "'" || c === "`") {
            quote = c;
        } else if (c === "[") {
            depth++;
        } else if (c === "]" && --depth === 0) {
            const arrayLiteral = code.slice(offset, i + 1);
            const parsed = vm.runInNewContext(`(${arrayLiteral})`, Object.create(null), { timeout: 500 });
            return JSON.parse(JSON.stringify(parsed));
        }
    }
    throw new Error(`${file}: unterminated mangayomiSources array`);
}

const rootUrl = httpUrl(base);
if (rootUrl.search || rootUrl.hash) throw new Error("PUBLIC_BASE must not contain a query or fragment.");
const publicBase = rootUrl.href.replace(/\/$/, "");

const entries = [];
const seenIds = new Map(); // id -> file

for (const [type, folder] of ["manga", "anime", "novel"].entries()) {
    const dir = path.join(rootDir, "extensions", folder);
    let names;
    try { names = await readdir(dir); }
    catch (e) {
        if (e.code === "ENOENT") continue;
        throw e;
    }
    // Process non-prefixed canonical files first (e.g., syosetu.js before noc_syosetu.js if identical multi-source file exists)
    const jsFiles = names
        .filter(f => f.endsWith(".js"))
        .sort((a, b) => (a.includes("_") - b.includes("_")) || a.localeCompare(b));

    for (const file of jsFiles) {
        if (!/^[a-z0-9][a-z0-9_.-]*\.js$/.test(file)) throw new Error(`Unsupported filename: ${file}`);
        const code = await readFile(path.join(dir, file), "utf8");
        if (Buffer.byteLength(code, "utf8") > 0xFFFFFF - (1 << 20)) {
            throw new Error(`${file}: exceeds Glitch source size limit (about 15 MiB)`);
        }
        new vm.Script(code, { filename: file });
        const sources = extractMangayomiSourcesLiteral(code, file);
        if (!Array.isArray(sources) || !sources.length) throw new Error(`${file}: empty metadata`);

        const specificIconName = file.replace(/(?:\.min)?\.js$/, ".png");
        const hasSpecificIcon = await fileExists(path.join(rootDir, "icon", specificIconName));
        const hasDefaultIcon = await fileExists(path.join(rootDir, "icon", "default.png"));
        const iconUrl = hasSpecificIcon
            ? `${publicBase}/icon/${specificIconName}`
            : hasDefaultIcon
                ? `${publicBase}/icon/default.png`
                : `${publicBase}/icon/ttks.png`;

        for (const rawEntry of sources) {
            if (!rawEntry || !Number.isInteger(rawEntry.id) || rawEntry.id < 1 || rawEntry.id > 2147483647) {
                throw new Error(`${file}: invalid source id`);
            }
            if (seenIds.has(rawEntry.id)) {
                console.warn(`Skipping duplicate source id ${rawEntry.id} (${rawEntry.name}) in ${folder}/${file} (already registered from ${seenIds.get(rawEntry.id)})`);
                continue;
            }
            const itemType = rawEntry.itemType ?? type;
            const isManga = rawEntry.isManga ?? (itemType === 0);
            const sourceCodeLanguage = rawEntry.sourceCodeLanguage ?? 1;
            if (itemType !== type || isManga !== (type === 0) || sourceCodeLanguage !== 1) {
                throw new Error(`${file}: itemType/isManga/sourceCodeLanguage mismatch`);
            }
            if (typeof rawEntry.name !== "string" || !rawEntry.name.trim() || !/^[a-z]{2}(?:-[a-z0-9]+)*$/.test(rawEntry.lang || "") || !/^\d+\.\d+\.\d+$/.test(rawEntry.version || "")) {
                throw new Error(`${file}: invalid name, lang or version`);
            }
            if (rawEntry.baseUrl) httpUrl(rawEntry.baseUrl);
            if (rawEntry.apiUrl) httpUrl(rawEntry.apiUrl);

            seenIds.set(rawEntry.id, `${folder}/${file}`);
            entries.push({
                ...rawEntry,
                itemType,
                isManga,
                sourceCodeLanguage,
                isNsfw: Boolean(rawEntry.isNsfw),
                hasCloudflare: Boolean(rawEntry.hasCloudflare),
                iconUrl,
                sourceCodeUrl: `${publicBase}/extensions/${folder}/${file}?v=${rawEntry.version}`
            });
        }
    }
}

if (!entries.length) throw new Error("No sources found under extensions/{manga,anime,novel}.");

await writeFile(path.join(rootDir, "index.json"), JSON.stringify(entries, null, 2) + "\n");
await writeFile(path.join(rootDir, "repo.json"), JSON.stringify({ name, website: publicBase }, null, 2) + "\n");
console.log(`Built ${entries.length} sources into index.json & repo.json`);
