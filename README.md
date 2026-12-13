# TTKS (`ttks.tw` · 天天看小說) Mangayomi Glitch 소설 확장 프로그램

`mangayomi-extension-authoring` 스킬(Mangayomi Glitch `v0.9.514` 기준) 규격으로 작성된 중화권 소설(`itemType: 2`) 단일 확장 프로그램 패키지입니다.

## 포함된 구성

- **[`novel/ttks.js`](novel/ttks.js)** (`v1.1.0`, `https://ttks.tw` · **TTKS 天天看小說**, `id: 692652651`)
  - **인기(`getPopular`)**: `https://ttks.tw/novel/rank`
  - **최신(`getLatestUpdates`)**: `https://ttks.tw/` 메인 페이지의 `class="pure-g update_chapter_list"` 섹션 직접 파싱
  - **필터(`getFilterList`)**: `https://ttks.tw/novel/class/*` 17개 실분류 + 직접 입력 + `/index_N` 페이지네이션 지원
  - **검색(`search`)**: `/novel/search?searchkey=...&searchtype=all` 다중 검색 결과 목록 + 단일 결과 일치 시 작품 상세 페이지 리다이렉트 자동 감지
  - **회차 순번 접두어 & `0번 가상 회차`**: URL 회차 순번(`/59.html` → `59 - 上架感言`) 접두어 부착 및 목차 최하단에 **`0 - [단어집 확인 / 초기 일괄 추출]`** 가상 회차 자동 배치
- **[`bifrost-plugin/`](bifrost-plugin/README.md)** (**Bifrost 네이티브 Go 플러그인 `novel-glossary.so`**)
  - 작품별 단어집을 서버 디스크의 실제 **`glossaries/<작품ID>.txt`** 파일로 영구 저장·핫리로드 (단어별 **등장 빈도 `# N회` 자동 집계 및 내림차순 정렬**)
  - 번역 완료된 모든 회차 결과를 **`chapters/<작품ID>/<회차ID>_chunk0.json`** 에 영구 저장하여 망가요미 캐시가 초기화되거나 기기를 바꿔도 `< 1ms` 즉시 반환(`X-Novel-Cache: HIT`) 및 진행 중 재시도 합류(`X-Novel-Cache: JOINED`) 지원

## 핵심 기능 요약 (`v1.1.0`)

1. **3대 번역기 정수 통합 프롬프트 + 8,000자 번호 유지 번역**
   - 배치번역기(용어집 최우선) + 프리필(무검열·과거형 서술) + 콜로모(1:1 줄 대응·중국어 한국 한자음 원칙) + 글리치(문장부호·화자별 말투 보존) 통합 지침 적용 및 사이트 도메인 홍보 워터마크 줄 자동 제거.
2. **`0번 가상 회차` 최대 1~100화 초기 단어집 일괄 추출**
   - 설정창 **`0번 회차 초기 단어집 일괄 추출 범위`** 에서 `10 / 20 / 30 / 50 / 75 / 100화` 선택 가능 (25화 단위 분할 추출 + 망가요미 40초 워커 제한 자동 체크포인트 이어받기 지원).
3. **단어 등장 빈도(`# N회`) 기록 및 LFU+코어 용어 우선 주입**
   - 원문 내 실제 등장 횟수를 집계하여 빈도 내림차순으로 정렬하며, 프롬프트에는 `(현재 회차 등장 단어 100%) + (작품 전체 최다 빈도 코어 용어 Top 35)`를 주입하고 용량 초과 시에도 고빈도 주인공·핵심 용어는 영구 보존합니다.
4. **양방향 단어집 수정 (`glossaries/<작품ID>.txt` 직접 수정 또는 `[replace:작품ID]` 통째 붙여넣기)**
   - Bifrost 서버의 `.txt` 파일을 직접 수정·저장하거나, `0번 회차` 화면의 `[replace:작품ID]` 블록을 복사·편집해 설정창에 붙여넣어 일괄 수정할 수 있습니다.

## 오프라인 검증 및 빌드

```bash
node tests/check-ttks.mjs
make -C bifrost-plugin test build

rm -rf dist
node ~/.gemini/skills/mangayomi-extension-authoring/scripts/build-repo.mjs \
  . dist "https://<사용자-정적-호스트-주소>" "TTKS Mangayomi Novel Repo"
```
