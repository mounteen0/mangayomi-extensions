# Bifrost Go 플러그인: `novel-glossary` (단어집 `.txt` 빈도 관리 + 회차 번역 영구 캐시)

망가요미 `TTKS (ttks.tw)` 확장 프로그램(`v1.1.0+`)과 연동하여 **작품별 고유명사 단어집(`.txt` 파일 + 등장 빈도 자동 집계)** 과 **번역 완료된 회차 결과(`chapters/<작품ID>/<회차>.json`)** 를 Bifrost 게이트웨이 서버 디스크에 영구 보관하는 네이티브 Go 플러그인입니다.

## 주요 기능

1. **실제 `.txt` 파일 기반 양방향 단어집 + 등장 빈도(`# N회`) 자동 기록**
   - 저장 경로: `<data_dir>/glossaries/<작품ID>.txt` (예: `zhenwenchangsheng.txt`)
   - 파일 형식 (메모장·VS Code 등에서 직접 편집 및 `Ctrl+S` 즉시 핫리로드 반영):
     ```text
     # 작품: 陣問長生 (zhenwenchangsheng)
     墨畫=묵화	# 412회
     道碑=도비	# 87회
     柳如煙=유여연	# 64회
     -特好看
     ```
   - **등장 빈도 내림차순 자동 정렬**: 주인공·핵심 세력·주요 경지가 항상 파일 최상단에 올라와 검수가 쉽고, 프롬프트 주입 시 **(현재 회차 등장 단어 100%) + (작품 전체 최다 빈도 코어 용어 Top 35)** 를 조합해 일관성을 유지합니다.
   - 텍스트 에디터로 번역어만 고치고 `# N회`를 지워도 기존 누적 빈도는 자동 유지되며, `-단어`로 적어두면 영구 제외됩니다.

2. **회차 번역 결과 서버 영구 저장 & 중복 호출 차단 (`In-Flight Join`)**
   - 저장 경로: `<data_dir>/chapters/<작품ID>/<회차ID>_chunk0.json`
   - 망가요미 앱 캐시가 날아가거나 앱을 재설치·다른 기기에서 열어도 이미 번역된 회차는 Bifrost가 LLM을 호출하지 않고 **`< 1ms` 만에 디스크에서 즉시 반환(`X-Novel-Cache: HIT`)** 합니다.
   - 망가요미에서 특정 회차만 재번역하기 위해 `회차 번역 내부 캐시 사용`을 끄고 열면 `X-Novel-Force-Refresh: 1`이 전달되어 해당 회차 파일만 새로 번역·덮어씁니다.
   - 응답이 34초를 넘어 망가요미에서 `[재시도]`를 눌렀을 때 Bifrost에서 이전 요청이 아직 진행 중이면, 새 LLM 호출을 보내지 않고 **진행 중인 요청에 합류(`X-Novel-Cache: JOINED`)** 해 완료 즉시 결과를 반환합니다.

3. **`0번 가상 회차` (최대 1~100화 초기 단어집 일괄 추출) 배치 저장**
   - 25화 단위 배치 진행 상태(`_meta.json` `completed_batches`)를 서버에 기록하여, 100화 추출 중 망가요미 40초 제한으로 한 번 끊기더라도 다시 `0번 회차`를 누르면 완료된 구간은 건너뛰고 나머지 회차부터 바로 이어서 추출합니다.

---

## 빌드 방법

> **주의**: Go 네이티브 플러그인(`.so`) 규격상 **실행 중인 Bifrost 바이너리와 동일한 OS/아키텍처, 동일한 Go 버전, 동일한 `github.com/maximhq/bifrost/core` 버전**으로 빌드해야 합니다 (`CGO_ENABLED=1` 동적 빌드된 Bifrost 기준).

```bash
# 현재 Bifrost의 core 버전에 맞추려면 (예: v1.20.0):
# go get github.com/maximhq/bifrost/core@<사용중인버전>

make deps
make test
make build
# -> build/novel-glossary.so 생성 (또는 make install 로 ~/.bifrost/plugins/ 복사)
```

## Bifrost `config.json` 등록 예시

```json
{
  "plugins": [
    {
      "name": "novel-glossary",
      "enabled": true,
      "path": "/경로/novel-glossary.so",
      "config": {
        "data_dir": "/var/lib/bifrost/novel-data",
        "max_prompt_core_terms": 35,
        "inflight_wait_sec": 31
      }
    }
  ]
}
```
