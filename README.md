# Mangayomi Glitch 확장 프로그램 저장소 (`mangayomi-personalization`)

**Mangayomi Glitch 통합 확장 프로그램 저장소**입니다. 하나의 저장소 URL로 포함된 모든 만화·애니·소설 확장을 설치·업데이트할 수 있습니다.

## 디렉터리 구조

```text
extensions/
├── manga/          # 만화·웹툰 확장 (itemType: 0)
│   └── hitomi.js
├── anime/          # 애니메이션·영상 확장 (itemType: 1)
│   └── hanimetv.js
└── novel/          # 소설 확장 (itemType: 2)
    ├── kakuyomu.js
    ├── syosetu.js
    ├── noc_syosetu.js
    └── ttks.js
icon/               # 확장별 아이콘 (<name>.png 또는 공용 아이콘)
scripts/
└── build-repo.mjs  # extensions/{manga,anime,novel} 스캔 후 index.json / repo.json 자동 생성
tests/              # 오프라인 검증 테스트
```

## 망가요미 앱에 저장소 추가

```text
https://raw.githubusercontent.com/mounteen0/mangayomi-personalization/main/index.json
```

## 오프라인 검증 및 저장소 인덱스 갱신

새 확장을 `extensions/manga/`, `extensions/anime/`, `extensions/novel/` 아래에 추가하거나 버전을 올린 뒤 아래 명령을 실행하면 루트 `index.json`이 자동으로 갱신됩니다.

```bash
node tests/check-ttks.mjs
node scripts/build-repo.mjs
```
