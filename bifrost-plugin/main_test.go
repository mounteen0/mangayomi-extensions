package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

func resetPluginStateForTest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	glossaryCacheMu.Lock()
	glossaryCache = make(map[string]*WorkGlossary)
	glossaryCacheMu.Unlock()

	inflightMu.Lock()
	inflights = make(map[string]*inflightCall)
	inflightMu.Unlock()

	if err := Init(map[string]any{
		"data_dir":              dir,
		"max_prompt_core_terms": float64(5),
		"inflight_wait_sec":     float64(5),
	}); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	return dir
}

func extractAssistantContent(t *testing.T, body []byte) string {
	t.Helper()
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("unmarshal response JSON: %v (raw=%s)", err, string(body))
	}
	if len(parsed.Choices) == 0 {
		t.Fatalf("expected at least 1 choice in %s", string(body))
	}
	return parsed.Choices[0].Message.Content
}

func TestGlossaryFrequencySortingManualEditAndChapterCache(t *testing.T) {
	dir := resetPluginStateForTest(t)
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	// 1. Initial translate request (Cache MISS)
	reqHTTP := &schemas.HTTPRequest{
		Method: "POST",
		Path:   "/v1/chat/completions",
		Headers: map[string]string{
			headerWorkID:    "zhenwenchangsheng",
			headerWorkTitle: "b64:" + base64.StdEncoding.EncodeToString([]byte("陣問長生")),
			headerAction:    "translate",
			headerChapterID: "1",
			headerChunkIndex: "0",
		},
	}
	shortResp, err := HTTPTransportPreHook(ctx, reqHTTP)
	if err != nil || shortResp != nil {
		t.Fatalf("expected cache miss pass-through, got resp=%v err=%v", shortResp, err)
	}

	userMsg := "[번역할 원문]\n[[1]] 墨畫看向道碑。墨畫又看了一眼墨畫的名字。\n[[2]] 道碑發光，特好看。"
	llmReq := &schemas.BifrostRequest{
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gemini-2.5-flash",
			Input: []schemas.ChatMessage{
				{
					Role:    schemas.ChatMessageRoleUser,
					Content: &schemas.ChatMessageContent{ContentStr: &userMsg},
				},
			},
		},
	}
	_, sc, err := PreLLMHook(ctx, llmReq)
	if err != nil || sc != nil {
		t.Fatalf("PreLLMHook failed: sc=%v err=%v", sc, err)
	}

	// Simulate LLM response with [[1]], [[2]] + ===GLOSSARY===
	llmOut := "[[1]] 묵화는 도비를 바라보았다. 묵화는 다시 한 번 묵화의 이름을 보았다.\n[[2]] 도비가 빛나니 참 보기 좋았다.\n===GLOSSARY===\n墨畫=묵화\n道碑=도비\n特好看=특호간"
	llmResp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			Model: "gemini-2.5-flash",
			Choices: []schemas.BifrostResponseChoice{
				{
					Index: 0,
					ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
						Message: &schemas.ChatMessage{
							Role:    schemas.ChatMessageRoleAssistant,
							Content: &schemas.ChatMessageContent{ContentStr: &llmOut},
						},
					},
				},
			},
		},
	}
	_, _, err = PostLLMHook(ctx, llmResp, nil)
	if err != nil {
		t.Fatalf("PostLLMHook failed: %v", err)
	}
	postHTTPResp := &schemas.HTTPResponse{
		StatusCode: 200,
		Headers:    map[string]string{},
		Body:       buildOpenAIChatResponseJSON("gemini-2.5-flash", llmOut),
	}
	if err := HTTPTransportPostHook(ctx, reqHTTP, postHTTPResp); err != nil {
		t.Fatalf("HTTPTransportPostHook failed: %v", err)
	}

	// Verify glossaries/zhenwenchangsheng.txt exists on disk with exact frequencies (墨畫=3회, 道碑=2회, 特好看=1회) sorted desc!
	txtPath := filepath.Join(dir, "glossaries", "zhenwenchangsheng.txt")
	rawTxtBytes, err := os.ReadFile(txtPath)
	if err != nil {
		t.Fatalf("read glossary txt: %v", err)
	}
	rawTxt := string(rawTxtBytes)
	if !strings.Contains(rawTxt, "墨畫=묵화\t# 3회") || !strings.Contains(rawTxt, "道碑=도비\t# 2회") {
		t.Fatalf("unexpected glossary txt content:\n%s", rawTxt)
	}
	if strings.Index(rawTxt, "墨畫=묵화") > strings.Index(rawTxt, "道碑=도비") {
		t.Fatalf("glossary txt must be sorted by occurrence frequency descending:\n%s", rawTxt)
	}

	// 2. Re-opening Chapter 1 must SHORT-CIRCUIT from Bifrost disk cache in HTTPTransportPreHook (0 LLM calls!)
	ctx2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	hitResp, err := HTTPTransportPreHook(ctx2, reqHTTP)
	if err != nil || hitResp == nil {
		t.Fatalf("expected disk cache HIT short-circuit, got resp=%v err=%v", hitResp, err)
	}
	if hitResp.Headers["X-Novel-Cache"] != "HIT" {
		t.Fatalf("expected X-Novel-Cache=HIT, got %v", hitResp.Headers)
	}
	if got := extractAssistantContent(t, hitResp.Body); !strings.Contains(got, "묵화는 도비를 바라보았다") {
		t.Fatalf("unexpected cached chapter content: %s", got)
	}

	// 3. Simulate human editing glossaries/zhenwenchangsheng.txt directly in Notepad/VS Code!
	// Change 墨畫=묵화 -> 墨畫=목화 (without typing # 3회 — frequency 3 must be preserved!) and block -特好看
	time.Sleep(15 * time.Millisecond)
	manualEdit := "# 작품: 陣問長生 (zhenwenchangsheng)\n墨畫=목화\n道碑=도비\t# 2회\n-特好看\n"
	if err := os.WriteFile(txtPath, []byte(manualEdit), 0o644); err != nil {
		t.Fatalf("manual edit write failed: %v", err)
	}

	// 4. Chapter 2 request must hot-reload manual .txt edit ("墨畫=목화") into PreLLMHook prompt & ignore blocked "-特好看"
	ctx3 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	reqCh2 := &schemas.HTTPRequest{
		Method: "POST",
		Path:   "/v1/chat/completions",
		Headers: map[string]string{
			headerWorkID:    "zhenwenchangsheng",
			headerAction:    "translate",
			headerChapterID: "2",
			headerChunkIndex: "0",
		},
	}
	if r, err := HTTPTransportPreHook(ctx3, reqCh2); err != nil || r != nil {
		t.Fatalf("expected miss on ch2, got %v %v", r, err)
	}
	userMsgCh2 := "[번역할 원문]\n[[1]] 墨畫再次走向道碑。"
	llmReqCh2 := &schemas.BifrostRequest{
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gemini-2.5-flash",
			Input: []schemas.ChatMessage{
				{
					Role:    schemas.ChatMessageRoleUser,
					Content: &schemas.ChatMessageContent{ContentStr: &userMsgCh2},
				},
			},
		},
	}
	_, _, _ = PreLLMHook(ctx3, llmReqCh2)
	injectedPrompt := *llmReqCh2.ChatRequest.Input[0].Content.ContentStr
	if !strings.Contains(injectedPrompt, "墨畫=목화") || strings.Contains(injectedPrompt, "特好看") {
		t.Fatalf("manual .txt edit & blocklist not reflected in injected prompt:\n%s", injectedPrompt)
	}
}

func TestInflightDeduplicationJoinsRetryWithoutDuplicateLLM(t *testing.T) {
	_ = resetPluginStateForTest(t)

	req1 := &schemas.HTTPRequest{
		Method: "POST",
		Path:   "/v1/chat/completions",
		Headers: map[string]string{
			headerWorkID:    "zhenwen",
			headerAction:    "translate",
			headerChapterID: "294",
			headerChunkIndex: "0",
		},
	}

	ctx1 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	r1, err := HTTPTransportPreHook(ctx1, req1)
	if err != nil || r1 != nil {
		t.Fatalf("req1 should start inflight miss, got %v %v", r1, err)
	}

	// Launch concurrent retry (req2) while req1 is mid-flight
	var wg sync.WaitGroup
	var joinedResp *schemas.HTTPResponse
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		joinedResp, _ = HTTPTransportPreHook(ctx2, req1)
	}()

	time.Sleep(40 * time.Millisecond)
	finalBody := buildOpenAIChatResponseJSON("gemini-2.5-flash", "[[1]] 제294장 귀가\n[[2]] 임서가 집에 돌아왔다.")
	_ = HTTPTransportPostHook(ctx1, req1, &schemas.HTTPResponse{
		StatusCode: 200,
		Headers:    map[string]string{},
		Body:       finalBody,
	})

	wg.Wait()
	if joinedResp == nil || joinedResp.Headers["X-Novel-Cache"] != "JOINED" {
		t.Fatalf("expected req2 to join inflight req1, got %v", joinedResp)
	}
	if got := extractAssistantContent(t, joinedResp.Body); !strings.Contains(got, "임서가 집에 돌아왔다") {
		t.Fatalf("unexpected joined content: %s", got)
	}
}
