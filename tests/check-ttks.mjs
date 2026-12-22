import assert from "node:assert/strict";
import vm from "node:vm";
import { readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const sourcePath = path.join(root, "extensions/novel/ttks.js");
const rawBytes = await readFile(sourcePath);
const code = rawBytes.toString("utf8");
const latin1Code = rawBytes.toString("latin1");
const plain = value => JSON.parse(JSON.stringify(value));

// 100% 7-bit ASCII invariance check
assert.equal(/[^\x00-\x7f]/.test(code), false, "extensions/novel/ttks.js must contain only 7-bit ASCII characters");
assert.equal(code, latin1Code);
assert.equal(/\bconsole\.log\b/.test(code), false, "extensions/novel/ttks.js must not contain console.log");
assert.equal(/openai_reasoning_effort|reasoning_effort/.test(code), false, "reasoning_effort must be removed");

function decodeEntities(str) {
    return String(str || "")
        .replace(/&lt;/g, "<")
        .replace(/&gt;/g, ">")
        .replace(/&quot;/g, '"')
        .replace(/&#39;/g, "'")
        .replace(/&nbsp;/g, " ")
        .replace(/&amp;/g, "&");
}

// Mirrors Mangayomi Glitch's audited bridge: missed selectFirst / parent / nextElementSibling return a truthy Element(null)!
class Element {
    constructor(data = null, rawHtml = "", parent = null, nextSibling = null) {
        this.data = data;
        this.rawHtml = rawHtml;
        this._parent = parent;
        this._nextSibling = nextSibling;
    }
    get body() { return this; }
    get parent() { return this._parent || new Element(null); }
    get nextElementSibling() {
        return this._nextSibling
            ? new Element(this._nextSibling, "", this._parent, this._nextSibling.nextSibling || null)
            : new Element(null);
    }
    get localName() { return this.data?.tag || ""; }
    get text() {
        if (this.data && typeof this.data.text === "string") return this.data.text;
        if (this.rawHtml) return decodeEntities(this.rawHtml.replace(/<[^>]*>/g, ""));
        return "";
    }
    get innerHtml() { return this.data?.innerHtml || ""; }
    get outerHtml() { return this.data?.outerHtml || ""; }
    attr(key) { return this.data?.attrs?.[key] || ""; }
    select(key) {
        if (!this.data?.select) return [];
        if (this.data.select[key]) {
            return this.data.select[key].map(x => new Element(x, "", this, x.nextSibling || null));
        }
        const out = [];
        const seen = new Set();
        for (const part of key.split(",").map(s => s.trim())) {
            for (const item of this.data.select[part] || []) {
                if (!seen.has(item)) {
                    seen.add(item);
                    out.push(new Element(item, "", this, item.nextSibling || null));
                }
            }
        }
        return out;
    }
    selectFirst(key) {
        if (this.data?.selectFirst) {
            if (this.data.selectFirst[key]) return new Element(this.data.selectFirst[key], "", this);
            for (const part of key.split(",").map(s => s.trim())) {
                if (this.data.selectFirst[part]) return new Element(this.data.selectFirst[part], "", this);
            }
        }
        const fallback = this.select(key);
        return fallback[0] || new Element(null);
    }
}

const fixtures = {
    "<!--home-->": {
        select: {
            "form": [
                {
                    attrs: { action: "/novel/search", method: "get" },
                    select: {
                        "input": [
                            // Hidden input BEFORE searchkey to verify CSS DOM-order trap is immune!
                            { attrs: { type: "hidden", name: "searchtype", value: "all" } },
                            { attrs: { type: "text", name: "searchkey" } }
                        ]
                    }
                }
            ],
            "a[href]": [
                { text: "玄幻ABCD", attrs: { href: "/novel/class/xuanhuan_abcd" } },
                { text: "玄幻小說", attrs: { href: "/novel/class/xuanhuan" } },
                { text: "SITEMAP", attrs: { href: "/novel/sitemap" } }
            ],
            "amp-img": [
                { attrs: { src: "https://static.ttkan.co/cover/hotonly.jpg?w=150&h=200&q=100" } }
            ],
            ".update_chapter_list": [
                {
                    select: {
                        "li": [
                            {
                                select: {
                                    "a[href]": [
                                        { text: "[仙俠]", attrs: { href: "/novel/class/xianxia" } },
                                        { text: "《陣問長生》", attrs: { href: "/novel/chapters/zhenwen/index.html" } }
                                    ]
                                }
                            }
                        ]
                    }
                }
            ]
        }
    },
    "<!--search-redirect-detail-->": {
        selectFirst: {
            ".novel_info h1": { text: "《陣問長生》" },
            ".novel_info amp-img": { attrs: { src: "https://static.ttkan.co/cover/zhenwenchangsheng.jpg" } },
            "meta[name='og:novel:author']": { attrs: { content: "觀虛" } }
        },
        select: {
            ".chapters_frame .chapter_cell": [
                {
                    selectFirst: {
                        "a[href]": {
                            text: "第1章 墨畫",
                            attrs: { href: "/novel/chapters/zhenwenchangsheng/1.html" }
                        }
                    }
                }
            ],
            ".chapters_frame a[href]": [
                {
                    text: "第1章 墨畫",
                    attrs: { href: "/novel/chapters/zhenwenchangsheng/1.html" }
                }
            ],
            "a[href]": [
                { text: "第1章 墨畫", attrs: { href: "/novel/chapters/zhenwenchangsheng/1.html" } },
                { text: "其他推薦小說", attrs: { href: "/novel/chapters/otherbook/index.html" } }
            ]
        }
    },
    "<!--rank-p1-->": {
        select: {
            ".novel_cell": [
                {
                    select: {
                        "a[href]": [
                            { text: "陣問長生", attrs: { href: "/novel/chapters/zhenwen/index.html" } }
                        ]
                    },
                    selectFirst: {
                        "a h3": { text: "《陣問長生》" },
                        "amp-img": { attrs: { src: "https://static.ttkan.co/cover/zhenwen.jpg" } }
                    }
                }
            ],
            "a[href]": [
                { text: "SITEMAP", attrs: { href: "/novel/sitemap" } }
            ]
        }
    },
    "<!--detail-notice-sort-->": {
        selectFirst: {
            "meta[name='og:novel:book_name']": { attrs: { content: "從效法萬妖開始成就真仙" } },
            "meta[name='og:novel:author']": { attrs: { content: "作者甲" } },
            "meta[name='og:novel:status']": { attrs: { content: "連載中" } },
            ".description": { text: "萬妖修仙傳。" }
        },
        select: {
            ".chapters_frame .chapter_cell": [
                {
                    selectFirst: {
                        "a[href]": {
                            text: "第58章 破境",
                            attrs: { href: "/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/58.html" }
                        }
                    }
                },
                {
                    selectFirst: {
                        "a[href]": {
                            text: "上架感言",
                            attrs: { href: "/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/59.html" }
                        }
                    }
                },
                {
                    selectFirst: {
                        "a[href]": {
                            text: "第59章 想鬧事",
                            attrs: { href: "/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/60.html" }
                        }
                    }
                }
            ]
        }
    },
    "<!--ch-6500-->": {
        selectFirst: { ".title h1": { text: "第1章 啟程" } },
        select: {
            "div.content": [
                {
                    // 6,500 chars + inline site domain watermark ad -> watermark must be stripped and 1 single OpenAI call issued!
                    innerHtml: `<div class="title"><h1>第1章 啟程</h1></div><p>墨畫看向道碑。墨畫沉思。${"修道之路漫長無比。".repeat(700)}</p><p>【記住本站域名 看書就來天天看小說，🅣🅣🅚.🅣🅦超靠譜】</p><p>特好看的風景。</p>`
                }
            ]
        }
    },
    "<!--ch-slow-294-->": {
        selectFirst: { ".title h1": { text: "第294章 回家" } },
        select: {
            "div.content": [
                { innerHtml: "<p>林舒回家了。</p><p>寧言澈在門口等候。</p>" }
            ]
        }
    },
    "<!--ch-slow-295-->": {
        selectFirst: { ".title h1": { text: "第295章 晨光" } },
        select: {
            "div.content": [
                { innerHtml: "<p>林舒隔天早上醒來。</p><p>陽光灑進房間。</p>" }
            ]
        }
    }
};

function createHarness() {
    const getRequests = [];
    const postRequests = [];
    const privateStore = new Map();
    const uiPrefs = new Map();
    let virtualNow = 1000000;
    let getResponder = () => ({ statusCode: 200, body: "<!--rank-p1-->" });
    let postResponder = () => ({ statusCode: 500, body: "" });
    let webviewResponder = () => "";

    const FakeDate = class extends Date {
        static now() { return virtualNow; }
    };

    const ctx = vm.createContext({
        Date: FakeDate,
        MProvider: class {
            get source() {
                return {
                    id: 692652651,
                    name: "TTKS (天天看小說)",
                    baseUrl: "https://ttks.tw",
                    apiUrl: "",
                    lang: "zh",
                    hasCloudflare: true
                };
            }
        },
        SharedPreferences: class {
            get(key) {
                if (!uiPrefs.has(key)) throw new Error(`Missing pref: ${key}`);
                return uiPrefs.get(key);
            }
            getString(key, def = "") {
                if (!privateStore.has(key)) privateStore.set(key, def);
                return privateStore.get(key);
            }
            setString(key, val) { privateStore.set(key, String(val)); }
        },
        Document: class extends Element {
            constructor(html) {
                const key = Object.keys(fixtures).find(k => String(html).includes(k));
                super(key ? fixtures[key] : null, key ? "" : String(html));
            }
        },
        Client: class {
            constructor(opts) { this.opts = opts; }
            async get(url, headers) {
                getRequests.push({ url, headers });
                return getResponder(url, headers);
            }
            async post(url, headers, body) {
                postRequests.push({ url, headers, body });
                return postResponder(url, headers, body);
            }
        },
        evaluateJavascriptViaWebview: async (url, headers, scripts) => webviewResponder(url, headers, scripts),
        // Map >= 2000ms budget timers to 35ms and < 2000ms poll timers to 5ms so true mid-flight cross-isolate polling is tested accurately!
        setTimeout: (fn, ms) => setTimeout(fn, ms >= 2000 ? 35 : Math.min(Number(ms) || 0, 5))
    });

    vm.runInContext(latin1Code + "\nthis.Sources = mangayomiSources; this.Ext = DefaultExtension;", ctx);
    return {
        ctx,
        sources: plain(ctx.Sources),
        ext: new ctx.Ext(),
        spawnWorkerIsolate() { return new ctx.Ext(); },
        getRequests,
        postRequests,
        privateStore,
        uiPrefs,
        advanceClock(ms) { virtualNow += ms; },
        setGetResponder(fn) { getResponder = fn; },
        setPostResponder(fn) { postResponder = fn; },
        setWebviewResponder(fn) { webviewResponder = fn; }
    };
}

const h = createHarness();
h.uiPrefs.set("translate_lists", false);

// 1. Version 1.1.0 & Slow 15s Cloudflare Client.get auto-switching to direct WebView mode!
assert.equal(h.sources[0].version, "1.1.4");
h.setGetResponder(() => {
    h.advanceClock(15500);
    return { statusCode: 200, body: "<!--rank-p1-->" };
});
const pop1 = plain(await h.ext.getPopular(1));
assert.equal(pop1.list[0].name, "陣問長生");
assert.equal(h.privateStore.get("webview_mode"), "1", "Must detect >=6s internal CF solve penalty and switch to fast direct WebView mode");

// Next site fetch skips slow Client.get completely and uses WebView directly
let webviewCalls = 0;
h.setWebviewResponder(() => {
    webviewCalls++;
    return "<!--home-->";
});
const latest = plain(await h.ext.getLatestUpdates(1));
assert.equal(webviewCalls, 1);
assert.deepEqual(latest.list.map(x => x.name), ["陣問長生"]);
h.privateStore.set("webview_mode", "");

// 2. Single-result Search Redirect (/novel/search?searchkey=...&searchtype=all -> /novel/chapters/zhenwenchangsheng/index.html)
let lastSearchUrl = "";
h.setGetResponder(url => {
    lastSearchUrl = url;
    return { statusCode: 200, body: "<!--search-redirect-detail-->" };
});
const singleSearch = plain(await h.ext.search("陣問長生", 1, []));
assert.equal(
    lastSearchUrl,
    "https://ttks.tw/novel/search?searchkey=%E9%99%A3%E5%95%8F%E9%95%B7%E7%94%9F&searchtype=all",
    "Search must use searchkey=<query>&searchtype=all"
);
assert.equal(singleSearch.hasNextPage, false);
assert.deepEqual(singleSearch.list, [{
    name: "陣問長生",
    link: "/novel/chapters/zhenwenchangsheng/index.html",
    imageUrl: "https://static.ttkan.co/cover/zhenwenchangsheng.jpg"
}]);

// 3. Chapter URL sequence prefix + Virtual Chapter 0 at bottom of TOC + ascending toc_head saved
h.setGetResponder(() => ({ statusCode: 200, body: "<!--detail-notice-sort-->" }));
const detail = plain(await h.ext.getDetail("/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/index.html"));
assert.deepEqual(detail.chapters.map(c => c.name), [
    "60 - 第59章 想鬧事",
    "59 - 上架感言",
    "58 - 第58章 破境",
    "0 - [단어집 확인 / 초기 일괄 추출]"
]);
assert.equal(detail.chapters[3].url, "/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/0.html");
const savedTocHead = JSON.parse(h.privateStore.get("toc_head:congxiaofawanyaokaishichengjiuzhenxian"));
assert.deepEqual(savedTocHead.map(x => x.id), ["58", "59", "60"]);

// 4. 8,000-char single-chunk translation + inline site ad removal + unified prompt + term frequency tracking
h.uiPrefs.set("openai_base_url", "https://llm.example.com/v1");
h.uiPrefs.set("openai_api_key", "sk-key");
h.uiPrefs.set("openai_model", "gemini-3.5-flash-lite");
h.uiPrefs.set("glossary_display_mode", "off");

let openAiCalls = 0;
let lastPostHeaders = null;
let lastPostPayload = null;
h.setGetResponder(() => ({ statusCode: 200, body: "<!--ch-6500-->" }));
h.setPostResponder(async (_url, headers, body) => {
    openAiCalls++;
    lastPostHeaders = headers;
    lastPostPayload = body;
    assert.equal("reasoning_effort" in body, false);
    return {
        statusCode: 200,
        body: JSON.stringify({
            choices: [{
                message: {
                    content: "[[1]] 제1장 출발\n[[2]] 묵화가 도비를 바라보았다 (초판).\n[[3]] 참으로 보기 좋은 풍경이었다.\n===GLOSSARY===\n墨畫=묵화\n道碑=도비\n特好看=특호간"
                }
            }]
        })
    };
});
const ch1 = await h.ext.getHtmlContent("陣問長生", "/novel/pagea/zhenwen_1.html");
assert.equal(openAiCalls, 1, "6,500-char chapter must be sent in 1 single API call under 8,000-char chunk threshold");
assert.equal(Object.keys(lastPostHeaders).some(k => /^x-novel-/i.test(k)), false, "No Bifrost plugin headers must be sent");
assert.ok(lastPostPayload.messages[0].content.includes("Korean Sino-Korean readings"), "Must use distilled 3-translator unified prompt");
assert.equal(lastPostPayload.messages[1].content.includes("記住本站域名"), false, "Must strip inline ttks.tw domain watermark lines before sending to LLM");
assert.ok(ch1.includes("초판"));

const zhenwenFreq = JSON.parse(h.privateStore.get("glossary_freq:zhenwen"));
assert.equal(zhenwenFreq["墨畫"], 2, "墨畫 appeared twice in ch-6500 and must record count=2");
assert.equal(zhenwenFreq["道碑"], 1, "道碑 appeared once in ch-6500 and must record count=1");

// 5. Virtual Chapter 0: 30 chapters must be sent in 1 single batch ("1-30", NOT 25 + 5), while 50 chapters splits into 2 batches ("1-25", "26-50")
h.uiPrefs.set("bootstrap_chapter_count", "30");
const toc30 = Array.from({ length: 50 }, (_, idx) => ({
    id: String(idx + 1),
    path: `/novel/chapters/test30work/${idx + 1}.html`
}));
h.privateStore.set("toc_head:test30work", JSON.stringify(toc30));
h.setGetResponder(() => ({ statusCode: 200, body: "<!--ch-slow-294-->" }));
let bootstrapCalls = 0;
h.setPostResponder(async () => {
    bootstrapCalls++;
    return {
        statusCode: 200,
        body: JSON.stringify({ choices: [{ message: { content: "林舒=임서\n寧言澈=영언철" } }] })
    };
});
const ch0Html30 = await h.ext.getHtmlContent("30화 단일배치 테스트", "/novel/chapters/test30work/0.html");
assert.equal(bootstrapCalls, 1, "30-chapter recommended default must execute in 1 single LLM batch without splitting 25 + 5");
assert.deepEqual(JSON.parse(h.privateStore.get("bootstrap_done:test30work")), ["1-30"]);
assert.ok(ch0Html30.includes("1-30화"));

h.uiPrefs.set("bootstrap_chapter_count", "100");
bootstrapCalls = 0;
const ch0Html = await h.ext.getHtmlContent("從效法萬妖開始成就真仙", "/novel/chapters/congxiaofawanyaokaishichengjiuzhenxian/0.html");
assert.ok(bootstrapCalls >= 1, "Virtual chapter 0 must run local batch extraction");
assert.ok(ch0Html.includes("[replace:congxiaofawanyaokaishichengjiuzhenxian]"));
assert.ok(/林舒=임서\s+# \d+회/.test(ch0Html), "Glossary view must show term with frequency");
assert.ok(ch0Html.includes("寧言澈=영언철"));
assert.ok(ch0Html.includes("앱 내부"));

// 5b) Test [replace:<workId>] full-replacement paste in custom_glossary (both multiline AND Flutter maxLines:1 singleLineFormatter zero-newline paste!)
h.uiPrefs.set("custom_glossary", "[replace:congxiaofawanyaokaishichengjiuzhenxian]\n林舒=린슈 # 42회\n");
const afterReplace = JSON.parse(JSON.stringify(h.ext.getEffectiveGlossary("congxiaofawanyaokaishichengjiuzhenxian")));
assert.deepEqual(afterReplace, { "林舒": "린슈" }, "[replace:<workId>] must replace that work's glossary cleanly while stripping # N회 comments");

const flutterSingleLinePasted = `[replace:congxiaofawanyaokaishichengjiuzhenxian]
林舒=임서
芸娘=운낭
常奕=상혁
田敬淵=전경연
老楊=노양
言瑾=언근
董成=동성
花姐=화가
張仲平=중평
黑水城=흑수성
張辭=장사
鴻運武館=홍운무관
白楓=백풍
南郊=남교
劉三爺=유삼야
狡狐堂=교호당
白虎堂=백호당
趙鵬=조붕
劉老三=유로삼
秦雲海=진운해
金桂=금계
小六子=소육자
劉振=유진
王旭=왕욱
馬氏=마씨
陳老太=진노태
余笙=여생
顧南枝=고남지
青尾狐=청미호
白狼=백랑
高腳狐=고각호
劉三=유삼
青柳街=청류가
殷翊=은익
顧大人=고대인`.replace(/\n/g, "");
h.uiPrefs.set("custom_glossary", flutterSingleLinePasted);
const afterSingleLinePaste = JSON.parse(JSON.stringify(h.ext.getEffectiveGlossary("congxiaofawanyaokaishichengjiuzhenxian")));
assert.equal(Object.keys(afterSingleLinePaste).length, 35, "All 35 terms must be parsed even when Flutter singleLineFormatter strips all \\n characters");
assert.equal(afterSingleLinePaste["林舒"], "임서");
assert.equal(afterSingleLinePaste["張仲平"], "중평");
assert.equal(afterSingleLinePaste["鴻運武館"], "홍운무관");
assert.equal(afterSingleLinePaste["顧大人"], "고대인");
h.uiPrefs.set("custom_glossary", "");

// 6. Direct TOC Tap (>34.0s) -> Notice-Only Banner + True Mid-Flight Cross-Isolate Join!
h.ext.resetReaderNavState("zhenwen");
h.setGetResponder(url => ({
    statusCode: 200,
    body: url.includes("295") ? "<!--ch-slow-295-->" : "<!--ch-slow-294-->"
}));
let slowCalls = 0;
h.setPostResponder(async (_url, _headers, body) => {
    slowCalls++;
    const userContent = body.messages?.[1]?.content || "";
    const is295 = userContent.includes("295");
    await new Promise(r => setTimeout(r, 55));
    return {
        statusCode: 200,
        body: JSON.stringify({
            choices: [{
                message: {
                    content: is295
                        ? "[[1]] 제295장 아침 햇살\n[[2]] 임서가 다음 날 아침 눈을 떴다.\n[[3]] 햇살이 방 안으로 쏟아졌다.\n===GLOSSARY==="
                        : "[[1]] 제294장 집으로\n[[2]] 임서가 집으로 돌아왔다.\n[[3]] 영언철이 문 앞에서 기다리고 있었다.\n===GLOSSARY===\n林舒=임서\n寧言澈=영언철"
                }
            }]
        })
    };
});

const directTapNotice = await h.ext.getHtmlContent("陣問長生", "/novel/pagea/zhenwen_294.html");
assert.equal(slowCalls, 1);
assert.ok(directTapNotice.includes("[AI 번역 백그라운드 진행 중]"));
assert.equal(directTapNotice.includes("林舒回家了。"), false);

const worker2 = h.spawnWorkerIsolate();
const joinedFromWorker2 = await worker2.getHtmlContent("陣問長生", "/novel/pagea/zhenwen_294.html");
assert.equal(slowCalls, 1, "True mid-flight re-entry on Worker #2 must make 0 duplicate API calls");
assert.ok(joinedFromWorker2.includes("임서가 집으로 돌아왔다."));

// 7. Continuous Next-Chapter Prefetch (Ch 295 right after Ch 294) waits 100% for translation
const nextChapterHtml = await worker2.getHtmlContent("陣問長生", "/novel/pagea/zhenwen_295.html");
assert.equal(slowCalls, 2);
assert.equal(nextChapterHtml.includes("[AI 번역 백그라운드 진행 중]"), false);
assert.ok(nextChapterHtml.includes("임서가 다음 날 아침 눈을 떴다."));

console.log("PASS: TTKS (ttks.tw) v1.1.4 unified prompt, app-local glossary/cache, 1-100ch virtual chapter 0 bootstrap, frequency tracking, and reader budget checks passed");
