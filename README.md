# Mangayomi Glitch 확장 프로그램 저장소 (`mangayomi-extensions`)

`mangayomi-extension-authoring` 스킬 규격으로 작성된 **Mangayomi Glitch 통합 확장 프로그램 저장소**입니다. 하나의 저장소 URL로 포함된 모든 확장을 설치·업데이트할 수 있습니다.

## 망가요미 앱에 저장소 추가

```
https://raw.githubusercontent.com/mounteen0/mangayomi-extensions/main/index.json
```

## 포함된 확장 목록

- **[`novel/ttks.js`](novel/ttks.js)** (`v1.1.4`, `https://ttks.tw` · **TTKS 天天看小說**, `itemType: 2` 소설, `id: 692652651`)
  - **인기(`getPopular`)**: `https://ttks.tw/novel/rank`
  - **최신(`getLatestUpdates`)**: `https://ttks.tw/` 메인 페이지의 `class="pure-g update_chapter_list"` 섹션 직접 파싱
  - **필터(`getFilterList`)**: `https://ttks.tw/novel/class/*` 17개 실분류 + 직접 입력 + `/index_N` 페이지네이션 지원
  - **검색(`search`)**: `/novel/search?searchkey=...&searchtype=all` 다중 검색 결과 목록 + 단일 결과 일치 시 작품 상세 페이지 리다이렉트 자동 감지
  - **회차 순번 접두어 & `0번 가상 회차`**: URL 회차 순번(`/59.html` → `59 - 上架感言`) 접두어 부착 및 목차 최하단에 **`0 - [단어집 확인 / 초기 일괄 추출]`** 가상 회차 자동 배치
  - **통합 프롬프트 · 단어집 · 캐시**: 3대 번역기 통합 지침 + `8,000자` 번호(`[[N]]`) 유지 번역, 초기 `1~30화` 단일 배치(최대 `100화` 분할) 단어집 추출, 등장 빈도(`# N회`) 기반 LFU+코어 용어 우선 주입, 단일 줄 입력창 `[replace:작품ID]` 통째 붙여넣기 자동 분리 지원

## 오프라인 검증 및 저장소 인덱스 빌드

```bash
node tests/check-ttks.mjs

rm -rf dist
node ~/.gemini/skills/mangayomi-extension-authoring/scripts/build-repo.mjs \
  . dist "https://raw.githubusercontent.com/mounteen0/mangayomi-extensions/main" "Mounteen Mangayomi Extensions"
cp dist/index.json dist/repo.json .
rm -rf dist
```
