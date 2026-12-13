package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	pluginName    = "novel-glossary"
	pluginVersion = "1.1.0"

	ctxStateKey schemas.BifrostContextKey = "novel-glossary-req-state"

	headerWorkID       = "X-Novel-Work-Id"
	headerWorkTitle    = "X-Novel-Work-Title"
	headerAction       = "X-Novel-Action"
	headerChapterID    = "X-Novel-Chapter-Id"
	headerChunkIndex   = "X-Novel-Chunk-Index"
	headerBatchKey     = "X-Novel-Batch-Key"
	headerForceRefresh = "X-Novel-Force-Refresh"
	headerUserRulesB64 = "X-Novel-User-Rules"
)

type PluginConfig struct {
	DataDir            string `json:"data_dir"`
	MaxPromptCoreTerms int    `json:"max_prompt_core_terms"`
	InflightWaitSec    int    `json:"inflight_wait_sec"`
}

type GlossaryTerm struct {
	Src   string `json:"src"`
	Dst   string `json:"dst"`
	Count int    `json:"count"`
	Order int    `json:"order"`
}

type WorkGlossary struct {
	WorkID    string
	Title     string
	Terms     map[string]*GlossaryTerm
	Deletions map[string]bool
	NextOrder int
	ModTime   time.Time
}

type WorkMeta struct {
	WorkID           string          `json:"work_id"`
	Title            string          `json:"title,omitempty"`
	CountedChunks    map[string]bool `json:"counted_chunks"`
	CompletedBatches map[string]bool `json:"completed_batches"`
	UpdatedAt        int64           `json:"updated_at"`
}

type CachedChapterChunk struct {
	WorkID    string `json:"work_id"`
	ChapterID string `json:"chapter_id"`
	ChunkIdx  string `json:"chunk_idx"`
	Model     string `json:"model"`
	Content   string `json:"content"`
	UpdatedAt int64  `json:"updated_at"`
}

type inflightCall struct {
	once       sync.Once
	done       chan struct{}
	statusCode int
	body       []byte
}

func (c *inflightCall) finish(status int, body []byte) {
	c.once.Do(func() {
		c.statusCode = status
		if len(body) > 0 {
			cp := make([]byte, len(body))
			copy(cp, body)
			c.body = cp
		}
		close(c.done)
	})
}

type requestState struct {
	Action           string
	WorkID           string
	WorkTitle        string
	ChapterID        string
	ChunkIdx         string
	BatchKey         string
	ForceRefresh     bool
	RawChineseSource string
	InflightKey      string
	Inflight         *inflightCall
	SavedInPostLLM   bool
}

var (
	cfgMu     sync.RWMutex
	pluginCfg = PluginConfig{
		DataDir:            "./novel-data",
		MaxPromptCoreTerms: 35,
		InflightWaitSec:    31,
	}

	workLocksMu sync.Mutex
	workLocks   = make(map[string]*sync.Mutex)

	glossaryCacheMu sync.Mutex
	glossaryCache   = make(map[string]*WorkGlossary)

	inflightMu sync.Mutex
	inflights  = make(map[string]*inflightCall)

	safeSlugRe     = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
	thinkBlockRe   = regexp.MustCompile(`(?is)<think\b[^>]*>.*?</think\s*>`)
	codeFenceRe    = regexp.MustCompile("(?s)^```(?:text|markdown)?\\s*\\n(.*?)\\n```\\s*$")
	glossarySepRe  = regexp.MustCompile(`(?im)\n\s*(?:={3,}\s*GLOSSARY\s*={3,}|#{2,}\s*GLOSSARY|\[GLOSSARY\])\s*(?:\n|$)`)
	freqCommentRe  = regexp.MustCompile(`#\s*(\d+)\s*(?:회|times|x)?`)
	trailingNoteRe = regexp.MustCompile(`\s*[（(][^）)]*[）)]\s*$`)
	replaceHdrRe   = regexp.MustCompile(`(?i)^\[replace\s*:\s*([a-zA-Z0-9._-]+)\]$`)
)

func getWorkLock(workID string) *sync.Mutex {
	workLocksMu.Lock()
	defer workLocksMu.Unlock()
	mu, ok := workLocks[workID]
	if !ok {
		mu = &sync.Mutex{}
		workLocks[workID] = mu
	}
	return mu
}

func sanitizeID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := safeSlugRe.ReplaceAllString(trimmed, "_")
	cleaned = strings.Trim(cleaned, "._")
	if len(cleaned) > 96 {
		cleaned = cleaned[:96]
	}
	return cleaned
}

func decodeMaybeBase64UTF8(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "b64:") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "b64:")); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return raw
}

func Init(config any) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()

	if m, ok := config.(map[string]any); ok {
		if dir, ok := m["data_dir"].(string); ok && strings.TrimSpace(dir) != "" {
			pluginCfg.DataDir = strings.TrimSpace(dir)
		}
		if v, ok := m["max_prompt_core_terms"].(float64); ok && int(v) > 0 {
			pluginCfg.MaxPromptCoreTerms = int(v)
		}
		if v, ok := m["inflight_wait_sec"].(float64); ok && int(v) >= 5 {
			pluginCfg.InflightWaitSec = int(v)
		}
	}

	if strings.HasPrefix(pluginCfg.DataDir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			pluginCfg.DataDir = filepath.Join(home, pluginCfg.DataDir[2:])
		}
	}

	if err := os.MkdirAll(filepath.Join(pluginCfg.DataDir, "glossaries"), 0o755); err != nil {
		return fmt.Errorf("novel-glossary: create glossaries dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(pluginCfg.DataDir, "chapters"), 0o755); err != nil {
		return fmt.Errorf("novel-glossary: create chapters dir: %w", err)
	}
	return nil
}

func GetName() string {
	return pluginName
}

func Cleanup() error {
	return nil
}

func getConfig() PluginConfig {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return pluginCfg
}

func glossaryFilePath(workID string) string {
	return filepath.Join(getConfig().DataDir, "glossaries", workID+".txt")
}

func chapterDirPath(workID string) string {
	return filepath.Join(getConfig().DataDir, "chapters", workID)
}

func chapterChunkPath(workID, chapterID, chunkIdx string) string {
	if chunkIdx == "" {
		chunkIdx = "0"
	}
	return filepath.Join(chapterDirPath(workID), fmt.Sprintf("%s_chunk%s.json", chapterID, chunkIdx))
}

func workMetaPath(workID string) string {
	return filepath.Join(chapterDirPath(workID), "_meta.json")
}

func atomicWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func hasCJK(s string) bool {
	for _, r := range s {
		if (r >= 0x3400 && r <= 0x9FFF) || (r >= 0xF900 && r <= 0xFAFF) {
			return true
		}
	}
	return false
}

func hasHangulOrAlnum(s string) bool {
	for _, r := range s {
		if (r >= 0xAC00 && r <= 0xD7A3) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func isValidExtractedTerm(src, dst string) bool {
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)
	if src == "" || dst == "" || src == dst {
		return false
	}
	srcRunes := len([]rune(src))
	dstRunes := len([]rune(dst))
	if srcRunes < 2 || srcRunes > 16 || dstRunes < 1 || dstRunes > 32 {
		return false
	}
	if !hasCJK(src) || !hasHangulOrAlnum(dst) {
		return false
	}
	if strings.ContainsAny(src, "=[]<>") || strings.ContainsAny(dst, "=[]<>") {
		return false
	}
	return true
}

func parseGlossaryText(workID string, raw string, prev *WorkGlossary) *WorkGlossary {
	wg := &WorkGlossary{
		WorkID:    workID,
		Terms:     make(map[string]*GlossaryTerm),
		Deletions: make(map[string]bool),
	}
	if prev != nil {
		wg.Title = prev.Title
	}

	scanner := bufio.NewScanner(strings.NewReader(raw))
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 2*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if idx := strings.Index(line, "작품:"); idx >= 0 {
				title := strings.TrimSpace(line[idx+len("작품:"):])
				if title != "" {
					wg.Title = title
				}
			}
			continue
		}
		if replaceHdrRe.MatchString(line) {
			continue
		}

		// Extract optional trailing frequency comment: e.g. "墨畫=묵화\t# 412회"
		parsedFreq := -1
		mainPart := line
		if hashIdx := strings.Index(line, "#"); hashIdx > 0 {
			commentPart := line[hashIdx:]
			mainPart = strings.TrimSpace(line[:hashIdx])
			if m := freqCommentRe.FindStringSubmatch(commentPart); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
					parsedFreq = n
				}
			}
		}

		// Deletion/block rule: "-特好看" or "!特好看"
		if (strings.HasPrefix(mainPart, "-") || strings.HasPrefix(mainPart, "!") || strings.HasPrefix(mainPart, "~")) && !strings.ContainsAny(mainPart, "=→:") {
			target := strings.TrimSpace(strings.TrimLeft(mainPart, "-!~"))
			if target != "" {
				wg.Deletions[target] = true
				delete(wg.Terms, target)
			}
			continue
		}

		var src, dst string
		for _, sep := range []string{"=", "->", "→", ":", "："} {
			if idx := strings.Index(mainPart, sep); idx >= 0 {
				src = strings.TrimSpace(strings.TrimLeft(mainPart[:idx], "-!~*• "))
				dst = strings.TrimSpace(mainPart[idx+len(sep):])
				break
			}
		}
		if src == "" || len([]rune(src)) > 24 {
			continue
		}
		if dst == "" || dst == "-" || dst == "삭제" || strings.EqualFold(dst, "delete") {
			wg.Deletions[src] = true
			delete(wg.Terms, src)
			continue
		}
		if len([]rune(dst)) > 40 {
			continue
		}

		count := 0
		if parsedFreq >= 0 {
			count = parsedFreq
		} else if prev != nil {
			if old, ok := prev.Terms[src]; ok {
				count = old.Count
			}
		}

		delete(wg.Deletions, src)
		wg.NextOrder++
		wg.Terms[src] = &GlossaryTerm{
			Src:   src,
			Dst:   dst,
			Count: count,
			Order: wg.NextOrder,
		}
	}
	return wg
}

func sortedTerms(wg *WorkGlossary) []*GlossaryTerm {
	list := make([]*GlossaryTerm, 0, len(wg.Terms))
	for _, t := range wg.Terms {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		if list[i].Order != list[j].Order {
			return list[i].Order < list[j].Order
		}
		return list[i].Src < list[j].Src
	})
	return list
}

func serializeGlossaryText(wg *WorkGlossary) string {
	var b strings.Builder
	if wg.Title != "" {
		fmt.Fprintf(&b, "# 작품: %s (%s)\n", wg.Title, wg.WorkID)
	} else {
		fmt.Fprintf(&b, "# 작품ID: %s\n", wg.WorkID)
	}
	b.WriteString("# 형식: 원문=한국어 (탭 뒤 # N회는 등장 빈도입니다. 수정 시 생략해도 유지되며, 영구 제외 단어는 -원문 으로 표기)\n")

	for _, t := range sortedTerms(wg) {
		if t.Count > 0 {
			fmt.Fprintf(&b, "%s=%s\t# %d회\n", t.Src, t.Dst, t.Count)
		} else {
			fmt.Fprintf(&b, "%s=%s\n", t.Src, t.Dst)
		}
	}

	if len(wg.Deletions) > 0 {
		dels := make([]string, 0, len(wg.Deletions))
		for k := range wg.Deletions {
			dels = append(dels, k)
		}
		sort.Strings(dels)
		for _, d := range dels {
			fmt.Fprintf(&b, "-%s\n", d)
		}
	}
	return b.String()
}

// loadWorkGlossaryLocked loads or hot-reloads glossaries/<workID>.txt. Caller must hold getWorkLock(workID).
func loadWorkGlossaryLocked(workID, workTitle string) *WorkGlossary {
	path := glossaryFilePath(workID)
	info, statErr := os.Stat(path)

	glossaryCacheMu.Lock()
	cached := glossaryCache[workID]
	glossaryCacheMu.Unlock()

	if statErr == nil && cached != nil && !info.ModTime().After(cached.ModTime) {
		if workTitle != "" && cached.Title == "" {
			cached.Title = workTitle
		}
		return cached
	}

	var wg *WorkGlossary
	if statErr == nil {
		rawBytes, err := os.ReadFile(path)
		if err == nil {
			wg = parseGlossaryText(workID, string(rawBytes), cached)
			wg.ModTime = info.ModTime()
		}
	}
	if wg == nil {
		wg = &WorkGlossary{
			WorkID:    workID,
			Title:     workTitle,
			Terms:     make(map[string]*GlossaryTerm),
			Deletions: make(map[string]bool),
		}
	} else if workTitle != "" && wg.Title == "" {
		wg.Title = workTitle
	}

	glossaryCacheMu.Lock()
	glossaryCache[workID] = wg
	glossaryCacheMu.Unlock()
	return wg
}

func saveWorkGlossaryLocked(wg *WorkGlossary) error {
	path := glossaryFilePath(wg.WorkID)
	content := serializeGlossaryText(wg)
	if err := atomicWriteFile(path, []byte(content)); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil {
		wg.ModTime = info.ModTime()
	}
	glossaryCacheMu.Lock()
	glossaryCache[wg.WorkID] = wg
	glossaryCacheMu.Unlock()
	return nil
}

func loadWorkMetaLocked(workID string) *WorkMeta {
	path := workMetaPath(workID)
	wm := &WorkMeta{
		WorkID:           workID,
		CountedChunks:    make(map[string]bool),
		CompletedBatches: make(map[string]bool),
	}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, wm)
		if wm.CountedChunks == nil {
			wm.CountedChunks = make(map[string]bool)
		}
		if wm.CompletedBatches == nil {
			wm.CompletedBatches = make(map[string]bool)
		}
	}
	return wm
}

func saveWorkMetaLocked(wm *WorkMeta) error {
	wm.UpdatedAt = time.Now().Unix()
	b, err := json.MarshalIndent(wm, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(workMetaPath(wm.WorkID), b)
}

// applyUserRulesLocked applies incremental overrides/deletions OR a [replace:<workId>] full replacement block.
func applyUserRulesLocked(wg *WorkGlossary, rawRules string) bool {
	rawRules = strings.TrimSpace(rawRules)
	if rawRules == "" {
		return false
	}

	lines := strings.Split(strings.ReplaceAll(rawRules, "\r\n", "\n"), "\n")
	// Check if user rules contain a [replace:<workID>] section targeting this specific work!
	inTargetReplace := false
	inOtherSection := false
	var replaceLines []string
	hasReplaceForThisWork := false

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if m := replaceHdrRe.FindStringSubmatch(trimmed); len(m) == 2 {
			targetID := sanitizeID(m[1])
			if strings.EqualFold(targetID, wg.WorkID) {
				inTargetReplace = true
				inOtherSection = false
				hasReplaceForThisWork = true
			} else {
				inTargetReplace = false
				inOtherSection = true
			}
			continue
		}
		if inTargetReplace {
			replaceLines = append(replaceLines, rawLine)
		} else if !inOtherSection {
			// Global rule line outside any [replace:...] block; handled below if no replace block
		}
	}

	if hasReplaceForThisWork {
		replaced := parseGlossaryText(wg.WorkID, strings.Join(replaceLines, "\n"), wg)
		replaced.Title = wg.Title
		wg.Terms = replaced.Terms
		wg.Deletions = replaced.Deletions
		wg.NextOrder = replaced.NextOrder
		return true
	}

	// Incremental patch rules (comma or newline separated, ignoring other works' [replace:other] blocks)
	mutated := false
	inOther := false
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := replaceHdrRe.FindStringSubmatch(trimmed); len(m) == 2 {
			inOther = !strings.EqualFold(sanitizeID(m[1]), wg.WorkID)
			continue
		}
		if inOther {
			continue
		}
		for _, tok := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == ',' || r == '，' }) {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			// Strip optional "# N회" comment
			if hIdx := strings.Index(tok, "#"); hIdx > 0 {
				tok = strings.TrimSpace(tok[:hIdx])
			}
			if (strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "!") || strings.HasPrefix(tok, "~")) && !strings.ContainsAny(tok, "=→:") {
				target := strings.TrimSpace(strings.TrimLeft(tok, "-!~"))
				if target != "" && (!wg.Deletions[target] || wg.Terms[target] != nil) {
					wg.Deletions[target] = true
					delete(wg.Terms, target)
					mutated = true
				}
				continue
			}
			for _, sep := range []string{"=", "->", "→", ":", "："} {
				if idx := strings.Index(tok, sep); idx >= 0 {
					src := strings.TrimSpace(strings.TrimLeft(tok[:idx], "-!~*• "))
					dst := strings.TrimSpace(tok[idx+len(sep):])
					if src == "" || len([]rune(src)) > 24 {
						break
					}
					if dst == "" || dst == "-" || dst == "삭제" || strings.EqualFold(dst, "delete") {
						if !wg.Deletions[src] || wg.Terms[src] != nil {
							wg.Deletions[src] = true
							delete(wg.Terms, src)
							mutated = true
						}
					} else if len([]rune(dst)) <= 40 {
						delete(wg.Deletions, src)
						if existing, ok := wg.Terms[src]; ok {
							if existing.Dst != dst {
								existing.Dst = dst
								mutated = true
							}
						} else {
							wg.NextOrder++
							wg.Terms[src] = &GlossaryTerm{Src: src, Dst: dst, Order: wg.NextOrder}
							mutated = true
						}
					}
					break
				}
			}
		}
	}
	return mutated
}

func selectPromptGlossaryLines(wg *WorkGlossary, chineseText string, maxCore int) []string {
	ordered := sortedTerms(wg)
	if len(ordered) == 0 {
		return nil
	}
	selected := make([]*GlossaryTerm, 0, maxCore+32)
	seen := make(map[string]bool)

	// 1) 100% of terms directly appearing in the current Chinese text (already sorted by frequency desc!)
	if chineseText != "" {
		for _, t := range ordered {
			if strings.Contains(chineseText, t.Src) {
				selected = append(selected, t)
				seen[t.Src] = true
			}
		}
	}

	// 2) Top-K highest-frequency core terms of the work for indirect/pronoun context consistency
	coreAdded := 0
	for _, t := range ordered {
		if coreAdded >= maxCore {
			break
		}
		if !seen[t.Src] {
			selected = append(selected, t)
			seen[t.Src] = true
			coreAdded++
		}
	}

	lines := make([]string, 0, len(selected))
	for _, t := range selected {
		lines = append(lines, fmt.Sprintf("%s=%s", t.Src, t.Dst))
	}
	return lines
}

func extractPromptSections(userContent string) (prefixBeforeGlossary string, existingGlossary string, sourceHeader string, rawChinese string) {
	// Locate [번역할 원문] or [추출할 원문]
	sourceMarkers := []string{"[번역할 원문]", "[추출할 원문]"}
	srcIdx := -1
	for _, m := range sourceMarkers {
		if idx := strings.Index(userContent, m); idx >= 0 {
			srcIdx = idx
			sourceHeader = m
			rawChinese = strings.TrimSpace(userContent[idx+len(m):])
			break
		}
	}
	if srcIdx < 0 {
		return "", "", "", userContent
	}

	head := strings.TrimSpace(userContent[:srcIdx])
	gMarker := "[고유명사 단어집]"
	if gIdx := strings.Index(head, gMarker); gIdx >= 0 {
		prefixBeforeGlossary = strings.TrimSpace(head[:gIdx])
		existingGlossary = strings.TrimSpace(head[gIdx+len(gMarker):])
	} else {
		prefixBeforeGlossary = head
	}
	return prefixBeforeGlossary, existingGlossary, sourceHeader, rawChinese
}

func extractGlossaryPairsFromLLM(rawOutput string, entireOutputIsGlossary bool) [][2]string {
	cleaned := strings.TrimSpace(thinkBlockRe.ReplaceAllString(rawOutput, ""))
	if m := codeFenceRe.FindStringSubmatch(cleaned); len(m) == 2 {
		cleaned = strings.TrimSpace(m[1])
	}

	glossarySection := ""
	if entireOutputIsGlossary {
		if loc := glossarySepRe.FindStringIndex(cleaned); loc != nil {
			glossarySection = strings.TrimSpace(cleaned[loc[1]:])
		} else {
			glossarySection = cleaned
		}
	} else {
		if loc := glossarySepRe.FindStringIndex(cleaned); loc != nil {
			glossarySection = strings.TrimSpace(cleaned[loc[1]:])
		}
	}
	if glossarySection == "" {
		return nil
	}

	var pairs [][2]string
	for _, rawLine := range strings.Split(strings.ReplaceAll(glossarySection, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimLeft(line, "-*• ")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if hIdx := strings.Index(line, "#"); hIdx > 0 {
			line = strings.TrimSpace(line[:hIdx])
		}
		for _, sep := range []string{"=", "->", "→", ":", "："} {
			if idx := strings.Index(line, sep); idx >= 0 {
				src := strings.TrimSpace(line[:idx])
				dst := strings.TrimSpace(trailingNoteRe.ReplaceAllString(line[idx+len(sep):], ""))
				if isValidExtractedTerm(src, dst) {
					pairs = append(pairs, [2]string{src, dst})
				}
				break
			}
		}
	}
	return pairs
}

func buildOpenAIChatResponseJSON(model, content string) []byte {
	if model == "" {
		model = "novel-glossary-cache"
	}
	payload := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-novel-%d", time.Now().UnixNano()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{
			{
				"index":         0,
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     0,
			"completion_tokens": 0,
			"total_tokens":      0,
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func buildGlossarySyncPayload(wg *WorkGlossary, wm *WorkMeta) string {
	batches := make([]string, 0, len(wm.CompletedBatches))
	for k := range wm.CompletedBatches {
		batches = append(batches, k)
	}
	sort.Strings(batches)

	terms := make([]map[string]any, 0, len(wg.Terms))
	for _, t := range sortedTerms(wg) {
		terms = append(terms, map[string]any{
			"src":   t.Src,
			"dst":   t.Dst,
			"count": t.Count,
		})
	}
	dels := make([]string, 0, len(wg.Deletions))
	for d := range wg.Deletions {
		dels = append(dels, d)
	}
	sort.Strings(dels)

	respObj := map[string]any{
		"work_id":           wg.WorkID,
		"title":             wg.Title,
		"txt":               serializeGlossaryText(wg),
		"terms":             terms,
		"deletions":         dels,
		"completed_batches": batches,
	}
	b, _ := json.Marshal(respObj)
	return string(b)
}

func HTTPTransportPreHook(ctx *schemas.BifrostContext, req *schemas.HTTPRequest) (*schemas.HTTPResponse, error) {
	rawWorkID := req.CaseInsensitiveHeaderLookup(headerWorkID)
	if rawWorkID == "" {
		return nil, nil
	}
	workID := sanitizeID(rawWorkID)
	if workID == "" {
		return nil, nil
	}

	action := strings.ToLower(strings.TrimSpace(req.CaseInsensitiveHeaderLookup(headerAction)))
	if action == "" {
		action = "translate"
	}
	workTitle := decodeMaybeBase64UTF8(req.CaseInsensitiveHeaderLookup(headerWorkTitle))
	userRules := decodeMaybeBase64UTF8(req.CaseInsensitiveHeaderLookup(headerUserRulesB64))
	forceRefresh := req.CaseInsensitiveHeaderLookup(headerForceRefresh) == "1"
	chapterID := sanitizeID(req.CaseInsensitiveHeaderLookup(headerChapterID))
	chunkIdx := sanitizeID(req.CaseInsensitiveHeaderLookup(headerChunkIndex))
	if chunkIdx == "" {
		chunkIdx = "0"
	}
	batchKey := sanitizeID(req.CaseInsensitiveHeaderLookup(headerBatchKey))

	// Apply any user rules and handle fast glossary read/sync short-circuits
	if action == "get-glossary" || action == "sync-glossary" {
		mu := getWorkLock(workID)
		mu.Lock()
		wg := loadWorkGlossaryLocked(workID, workTitle)
		wm := loadWorkMetaLocked(workID)
		if userRules != "" {
			if applyUserRulesLocked(wg, userRules) {
				_ = saveWorkGlossaryLocked(wg)
			}
		} else if action == "sync-glossary" {
			// Also check if rules were passed inside the JSON request body user message
			var bodyObj struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			if json.Unmarshal(req.Body, &bodyObj) == nil {
				for _, m := range bodyObj.Messages {
					if m.Role == "user" && applyUserRulesLocked(wg, m.Content) {
						_ = saveWorkGlossaryLocked(wg)
					}
				}
			}
		}
		payload := buildGlossarySyncPayload(wg, wm)
		mu.Unlock()

		return &schemas.HTTPResponse{
			StatusCode: 200,
			Headers: map[string]string{
				"Content-Type":   "application/json; charset=utf-8",
				"X-Novel-Plugin": pluginName + "/" + pluginVersion,
				"X-Novel-Cache":  "HIT",
			},
			Body: buildOpenAIChatResponseJSON("novel-glossary", payload),
		}, nil
	}

	if userRules != "" {
		mu := getWorkLock(workID)
		mu.Lock()
		wg := loadWorkGlossaryLocked(workID, workTitle)
		if applyUserRulesLocked(wg, userRules) {
			_ = saveWorkGlossaryLocked(wg)
		}
		mu.Unlock()
	}

	// 1) Check persistent server disk cache for chapter translation or bootstrap batch
	if !forceRefresh {
		if action == "translate" && chapterID != "" {
			if rawBytes, err := os.ReadFile(chapterChunkPath(workID, chapterID, chunkIdx)); err == nil {
				var cached CachedChapterChunk
				if json.Unmarshal(rawBytes, &cached) == nil && cached.Content != "" {
					return &schemas.HTTPResponse{
						StatusCode: 200,
						Headers: map[string]string{
							"Content-Type":   "application/json; charset=utf-8",
							"X-Novel-Plugin": pluginName + "/" + pluginVersion,
							"X-Novel-Cache":  "HIT",
						},
						Body: buildOpenAIChatResponseJSON(cached.Model, cached.Content),
					}, nil
				}
			}
		} else if action == "bootstrap-glossary" && batchKey != "" {
			mu := getWorkLock(workID)
			mu.Lock()
			wm := loadWorkMetaLocked(workID)
			alreadyDone := wm.CompletedBatches[batchKey]
			var payload string
			if alreadyDone {
				wg := loadWorkGlossaryLocked(workID, workTitle)
				payload = buildGlossarySyncPayload(wg, wm)
			}
			mu.Unlock()
			if alreadyDone {
				return &schemas.HTTPResponse{
					StatusCode: 200,
					Headers: map[string]string{
						"Content-Type":   "application/json; charset=utf-8",
						"X-Novel-Plugin": pluginName + "/" + pluginVersion,
						"X-Novel-Cache":  "HIT",
					},
					Body: buildOpenAIChatResponseJSON("novel-glossary", payload),
				}, nil
			}
		}
	}

	// 2) Deduplicate concurrent/retried in-flight requests so [재시도] joins the running job with 0 extra LLM calls!
	var inflightKey string
	if action == "translate" && chapterID != "" {
		inflightKey = fmt.Sprintf("translate:%s:%s:%s", workID, chapterID, chunkIdx)
	} else if action == "bootstrap-glossary" && batchKey != "" {
		inflightKey = fmt.Sprintf("bootstrap:%s:%s", workID, batchKey)
	}

	var myCall *inflightCall
	if inflightKey != "" {
		inflightMu.Lock()
		existing := inflights[inflightKey]
		if existing == nil {
			myCall = &inflightCall{done: make(chan struct{})}
			inflights[inflightKey] = myCall
		}
		inflightMu.Unlock()

		if existing != nil {
			waitSec := getConfig().InflightWaitSec
			select {
			case <-existing.done:
				if existing.statusCode >= 200 && existing.statusCode < 300 && len(existing.body) > 0 {
					return &schemas.HTTPResponse{
						StatusCode: existing.statusCode,
						Headers: map[string]string{
							"Content-Type":   "application/json; charset=utf-8",
							"X-Novel-Plugin": pluginName + "/" + pluginVersion,
							"X-Novel-Cache":  "JOINED",
						},
						Body: existing.body,
					}, nil
				}
			case <-time.After(time.Duration(waitSec) * time.Second):
				return &schemas.HTTPResponse{
					StatusCode: 504,
					Headers: map[string]string{
						"Content-Type":   "application/json; charset=utf-8",
						"X-Novel-Plugin": pluginName + "/" + pluginVersion,
					},
					Body: []byte(`{"error":{"message":"AI 번역이 Bifrost 서버에서 계속 진행 중입니다. 몇 초 뒤 [재시도]를 누르면 완료된 번역본이 바로 열립니다.","type":"novel_translation_pending"}}`),
				}, nil
			}
		}
	}

	state := &requestState{
		Action:       action,
		WorkID:       workID,
		WorkTitle:    workTitle,
		ChapterID:    chapterID,
		ChunkIdx:     chunkIdx,
		BatchKey:     batchKey,
		ForceRefresh: forceRefresh,
		InflightKey:  inflightKey,
		Inflight:     myCall,
	}
	ctx.SetValue(ctxStateKey, state)
	return nil, nil
}

func PreRequestHook(_ *schemas.BifrostContext, _ *schemas.BifrostRequest) error {
	return nil
}

func PreLLMHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	state, ok := ctx.Value(ctxStateKey).(*requestState)
	if !ok || state == nil || req == nil || req.ChatRequest == nil || len(req.ChatRequest.Input) == 0 {
		return req, nil, nil
	}

	userIdx := -1
	for i := len(req.ChatRequest.Input) - 1; i >= 0; i-- {
		if req.ChatRequest.Input[i].Role == schemas.ChatMessageRoleUser &&
			req.ChatRequest.Input[i].Content != nil &&
			req.ChatRequest.Input[i].Content.ContentStr != nil {
			userIdx = i
			break
		}
	}
	if userIdx < 0 {
		return req, nil, nil
	}

	origUserText := *req.ChatRequest.Input[userIdx].Content.ContentStr
	prefix, clientGlossary, sourceHeader, rawChinese := extractPromptSections(origUserText)
	state.RawChineseSource = rawChinese

	mu := getWorkLock(state.WorkID)
	mu.Lock()
	wg := loadWorkGlossaryLocked(state.WorkID, state.WorkTitle)

	// Migrate existing client-side terms automatically if server .txt is brand new
	if len(wg.Terms) == 0 && len(wg.Deletions) == 0 && clientGlossary != "" {
		seeded := parseGlossaryText(state.WorkID, clientGlossary, wg)
		if len(seeded.Terms) > 0 {
			for k, v := range seeded.Terms {
				wg.Terms[k] = v
			}
			wg.NextOrder = seeded.NextOrder
			_ = saveWorkGlossaryLocked(wg)
		}
	}

	maxCore := getConfig().MaxPromptCoreTerms
	if state.Action == "bootstrap-glossary" {
		maxCore = 150
	}
	glossaryLines := selectPromptGlossaryLines(wg, rawChinese, maxCore)
	mu.Unlock()

	if sourceHeader != "" && len(glossaryLines) > 0 {
		var rebuilt strings.Builder
		if prefix != "" {
			rebuilt.WriteString(prefix)
			rebuilt.WriteString("\n\n")
		}
		if state.Action == "bootstrap-glossary" {
			rebuilt.WriteString("[기존 등록 단어집 (동일 표기 유지·중복 출력 가능)]\n")
		} else {
			rebuilt.WriteString("[고유명사 단어집]\n")
		}
		rebuilt.WriteString(strings.Join(glossaryLines, "\n"))
		rebuilt.WriteString("\n\n")
		rebuilt.WriteString(sourceHeader)
		rebuilt.WriteString("\n")
		rebuilt.WriteString(rawChinese)

		updated := rebuilt.String()
		req.ChatRequest.Input[userIdx].Content.ContentStr = &updated
		req.ChatRequest.RawRequestBody = nil
	}

	return req, nil, nil
}

func PostLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	state, ok := ctx.Value(ctxStateKey).(*requestState)
	if !ok || state == nil {
		return resp, bifrostErr, nil
	}
	if bifrostErr != nil || resp == nil || resp.ChatResponse == nil || len(resp.ChatResponse.Choices) == 0 {
		return resp, bifrostErr, nil
	}

	choice := resp.ChatResponse.Choices[0]
	if choice.ChatNonStreamResponseChoice == nil ||
		choice.ChatNonStreamResponseChoice.Message == nil ||
		choice.ChatNonStreamResponseChoice.Message.Content == nil ||
		choice.ChatNonStreamResponseChoice.Message.Content.ContentStr == nil {
		return resp, bifrostErr, nil
	}

	rawAssistant := *choice.ChatNonStreamResponseChoice.Message.Content.ContentStr
	if strings.TrimSpace(rawAssistant) == "" {
		return resp, bifrostErr, nil
	}

	isBootstrap := state.Action == "bootstrap-glossary"
	pairs := extractGlossaryPairsFromLLM(rawAssistant, isBootstrap)

	mu := getWorkLock(state.WorkID)
	mu.Lock()
	wg := loadWorkGlossaryLocked(state.WorkID, state.WorkTitle)
	wm := loadWorkMetaLocked(state.WorkID)
	if state.WorkTitle != "" && wm.Title == "" {
		wm.Title = state.WorkTitle
	}

	glossaryMutated := false
	metaMutated := false

	for _, pair := range pairs {
		src, dst := pair[0], pair[1]
		if wg.Deletions[src] {
			continue
		}
		if _, exists := wg.Terms[src]; !exists {
			wg.NextOrder++
			wg.Terms[src] = &GlossaryTerm{
				Src:   src,
				Dst:   dst,
				Count: 0,
				Order: wg.NextOrder,
			}
			glossaryMutated = true
		}
	}

	// Count exact Chinese term occurrences once per distinct chapter chunk / bootstrap batch
	countKey := ""
	if isBootstrap && state.BatchKey != "" {
		countKey = "batch:" + state.BatchKey
	} else if state.ChapterID != "" {
		countKey = fmt.Sprintf("ch:%s:%s", state.ChapterID, state.ChunkIdx)
	}

	shouldCount := state.RawChineseSource != "" && (countKey == "" || !wm.CountedChunks[countKey])
	if shouldCount {
		for _, term := range wg.Terms {
			occ := strings.Count(state.RawChineseSource, term.Src)
			if occ > 0 {
				term.Count += occ
				glossaryMutated = true
			}
		}
		if countKey != "" {
			wm.CountedChunks[countKey] = true
			metaMutated = true
		}
	}

	if isBootstrap && state.BatchKey != "" && !wm.CompletedBatches[state.BatchKey] {
		wm.CompletedBatches[state.BatchKey] = true
		metaMutated = true
	}

	if glossaryMutated {
		_ = saveWorkGlossaryLocked(wg)
	}
	if metaMutated {
		_ = saveWorkMetaLocked(wm)
	}

	if isBootstrap {
		syncPayload := buildGlossarySyncPayload(wg, wm)
		resp.ChatResponse.Choices[0].ChatNonStreamResponseChoice.Message.Content.ContentStr = &syncPayload
	} else if state.ChapterID != "" {
		rec := CachedChapterChunk{
			WorkID:    state.WorkID,
			ChapterID: state.ChapterID,
			ChunkIdx:  state.ChunkIdx,
			Model:     resp.ChatResponse.Model,
			Content:   rawAssistant,
			UpdatedAt: time.Now().Unix(),
		}
		if b, err := json.MarshalIndent(rec, "", "  "); err == nil {
			_ = atomicWriteFile(chapterChunkPath(state.WorkID, state.ChapterID, state.ChunkIdx), b)
		}
	}
	state.SavedInPostLLM = true
	mu.Unlock()

	return resp, bifrostErr, nil
}

func HTTPTransportPostHook(ctx *schemas.BifrostContext, _ *schemas.HTTPRequest, resp *schemas.HTTPResponse) error {
	state, ok := ctx.Value(ctxStateKey).(*requestState)
	if !ok || state == nil {
		return nil
	}
	if resp != nil {
		if resp.Headers == nil {
			resp.Headers = make(map[string]string)
		}
		resp.Headers["X-Novel-Plugin"] = pluginName + "/" + pluginVersion
		if _, has := resp.Headers["X-Novel-Cache"]; !has {
			resp.Headers["X-Novel-Cache"] = "MISS"
		}
	}
	if state.Inflight != nil {
		inflightMu.Lock()
		if inflights[state.InflightKey] == state.Inflight {
			delete(inflights, state.InflightKey)
		}
		inflightMu.Unlock()

		status := 500
		var body []byte
		if resp != nil {
			status = resp.StatusCode
			body = bytes.Clone(resp.Body)
		}
		state.Inflight.finish(status, body)
	}
	return nil
}

func HTTPTransportResponseHeadersHook(_ *schemas.BifrostContext, _ *schemas.HTTPRequest, _ *schemas.HTTPResponseMetadata) error {
	return nil
}

func HTTPTransportStreamChunkHook(_ *schemas.BifrostContext, _ *schemas.HTTPRequest, chunk *schemas.BifrostStreamChunk) (*schemas.BifrostStreamChunk, error) {
	return chunk, nil
}
