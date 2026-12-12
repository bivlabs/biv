<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/biv-core-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/biv-core-lockup-light.svg">
    <img alt="Biv Core" src="../docs/assets/biv-core-lockup-light.svg" width="240">
  </picture>
</p>

<p align="center">
  <b>Biv를 움직이는 로컬 엔진이에요.</b><br>이 컴퓨터에서 계정과 모델 호출, 도구 실행, 대화를 한곳에서 맡아 실행해요.
</p>

<p align="center">
  <a href="#설치">설치</a> ·
  <a href="#빠른-시작">빠른 시작</a> ·
  <a href="#계정">계정</a> ·
  <a href="#모델-자리">모델 자리</a> ·
  <a href="#문서">문서</a> ·
  <a href="README.md">English</a>
</p>

Biv Core는 이 컴퓨터에서 [Biv](../README.ko.md) 뒤에서 실행되는 로컬 엔진이에요. 계정, 진행 중인 작업, 도구 실행을 비공개 소켓 뒤 한곳에서 맡기 때문에 Biv는 계정 정보를 보관하지 않고, 터미널 창을 닫아도 작업은 계속 진행돼요.

> [!NOTE]
> Apple silicon Mac용 **공개 베타**예요. 지금 바로 쓸 수 있고, 앞으로 계속 바뀌어요. Linux에서도 빌드되지만 아직 테스트하지 않았어요.

## 하는 일

세션은 한 폴더에서 이어지는 대화 하나이고, 그 안의 요청 하나하나가 실행이에요.

- **모델 연결.** ChatGPT 구독, 설치된 Claude Code를 거치는 Claude 구독, OpenAI·Anthropic API 키를 써요. 제공사와 로그인 방식, 모델을 정해 요청한 실행은 그 경로에 머물고, 같은 세션의 다음 실행도 같은 경로를 이어 써요. 실패해도 다른 계정이나 API 키로 넘어가지 않아요. 두 구독 모델 가운데 고르는 것은 [모델 자리](#모델-자리)뿐이며, 아래 규칙을 따라요.
- **도구.** 파일, 셸 명령, 오래 실행되는 터미널 프로세스. 제공사 자체 검색을 쓰는 웹 검색과 웹 페이지 읽기. 언어 서버로 만드는 코드 지도(심볼, 정의, 참조, 진단). 형식에 맞춘 문서 읽기: PDF, 이미지, Office와 OpenDocument 파일, EPUB, HWP와 HWPX, Jupyter 노트북. 브라우저, `biv-video`로 보는 영상의 장면, 그리고 Biv가 `biv-computer`를 시작한 뒤에는 이 컴퓨터의 앱.
- **남는 실행 기록.** 모든 실행을 기록해요. 세션을 이어 가고, 어느 턴 뒤에서든 포크하고, 세션을 내보냈다가 다시 가져올 수 있어요. 재시작하면 끝나지 않은 실행은 '중단됨'으로 남고, 그 효과를 다시 실행하지 않아요.
- **긴 작업.** 제공사 자체 압축, 횟수가 정해진 재시도, 예산이 있는 목표, 하위 작업과 팀, 작업 그래프, 실행 중 방향 지시, 후속 작업 대기열.
- **메모리와 스킬.** 범위와 버전이 남는 메모리 노트. 등록된 팩과 `.agents/skills` 폴더의 스킬을 크기 예산 안에서 모델에게 보여 줘요. 폴더가 따로 가진 스킬은 그 폴더를 한 번 허락한 뒤에만 불러와요.
- **안전장치.** 클라이언트마다 권한과 작업 폴더 범위가 있어요. `sudo`나 강제 푸시 같은 명령은 사고 방지 장치가 거절하고, `guarded` 정책은 `git push` 같은 위험한 호출 앞에서 한 번 확인을 받아요. 결과에 근거 없는 주장이나 새 TODO, 건너뛴 테스트가 남아 있으면 완료 점검이 목표를 끝내지 않아요.
- **사용량 보기.** 구독이 알려 주는 사용 한도(얼마나 남았고 언제 초기화되는지), 토큰 사용량, 컴퓨터 부하를 보여 줘요.

## 설치

보통은 [Biv](../README.ko.md)와 함께 한 줄로 설치해요.

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | sh
```

Apple silicon Mac에서 실행돼요. GitHub에서 서명된 네 프로그램을 받아 배포 목록(인벤토리)과 Developer ID 서명 기록에 하나씩 맞춰 본 뒤 `~/.biv/bin`에 넣어요(다른 폴더는 `BIV_INSTALL_DIR`로 정해요). 그 폴더를 셸 로그인 파일(zsh는 `~/.zprofile`)에 적어 `PATH`에 넣어요. 터미널에서 실행하면 이어서 바로 `biv setup`으로 넘어가 Biv Core를 시작하고 Biv를 연결하므로, Biv Core 명령을 직접 쓸 일이 없어요.

Go 1.26 이상을 쓴다면 저장소를 받아 직접 빌드해도 돼요. 이 모듈이 요구하는 Go 1.27.4 도구는 `go`가 알아서 받아요.

```sh
git clone https://github.com/bivlabs/biv
cd biv/core
GOWORK=off go build -o ../bin/biv-core ./cmd/biv-core
```

Biv Core를 다른 빌드로 바꾼 뒤에는 `biv setup`을 다시 실행해 주세요. Biv는 자기에게 등록된 빌드만 시작해요.

## 빠른 시작

Biv Core를 직접 실행할 때:

```sh
biv-core init                                # 이 컴퓨터의 비공개 런타임 폴더 만들기
biv-core start                               # Biv Core를 백그라운드에서 시작
biv-core auth login --provider openai        # ChatGPT: 브라우저에서 로그인 마치기
biv-core claude-code enable --accept-terms   # Claude: 설치된 Claude Code를 거쳐 실행
biv-core run --provider openai --auth oauth --model MODEL \
  --prompt 'Summarize this repository'
biv-core status                              # 실행 목록
biv-core stop
```

이 명령들은 이 컴퓨터의 관리 키로 실행되며, 내 사용자 계정만 읽을 수 있어요. 모든 명령은 `biv-core help`에서 볼 수 있어요. Biv Core는 데이터를 `~/.biv/core`에 두며, 다른 폴더를 쓰려면 `--data-dir DIR`을 붙여요.

## 계정

| 경로 | 로그인 방법 |
|---|---|
| ChatGPT 구독 | 브라우저에서 OpenAI 로그인 페이지로 진행해요(로그인 화면에 “Codex”라고 표시돼요). OpenAI 약관이 적용돼요. |
| Claude 구독 | 설치된 [Claude Code](https://code.claude.com)를 거쳐서만 연결해요. 로그인은 Claude Code가 직접 관리하고 Biv Core는 그 토큰을 읽지 않아요. 먼저 [Anthropic 약관](https://code.claude.com/docs/en/legal-and-compliance)을 읽어 주세요. 동의하기 전에는 이 경로가 꺼져 있어요. |
| OpenAI·Anthropic API 키 | 가려진 입력란에 넣거나 환경 변수에서 가져오며, 암호화해 보관해요. API 키 모델을 고를 때만 써요. |

## 모델 자리

모델 자리(slot)는 이름을 붙여 둔 모델 선택이에요. 클라이언트가 이름으로 자리를 요청하면 Biv Core가 그 이름에 맞는 모델을 정해요. 자리마다 구독 경로의 모델 하나를 정하고, 다른 제공사 구독의 대체 모델을 하나 더 정할 수 있어요. 첫 모델의 사용 한도가 `switch_at_percent` 이하로 남고 대체 모델에 더 많이 남았으면 대체 모델이 실행을 맡아요. Biv 대화에서는 다른 구독으로 옮겨도 된다고 허락한 뒤에만 그래요. 쓸 수 있는 로그인이 없는 경로(저장된 ChatGPT 로그인이 없거나, Claude Code 경로가 꺼져 있거나 설치·로그인되지 않은 경우)는 건너뛰어요. 첫 모델의 경로가 그러면 대체 모델이 실행을 맡고, 로그인이 없는 대체 모델은 쓰지 않아요. 그래서 GPT 모델과 Claude 모델을 함께 정한 자리는 어느 한쪽 구독만 있어도 실행돼요. 쓸 수 있는 경로가 하나도 없으면 실행 요청은 `409 slot_unavailable`로 거절되고 각 경로와 그 이유를 알려 주며, 목표는 로그인될 때까지 기다려요. `stop_at_percent` 이하로 남은 경로는 쓰지 않아요. 자리는 API 키나 다른 계정으로 넘어가지 않아요.

`biv setup`은 자리가 없는 Biv Core에 자리를 채우고, 이미 있는 자리는 그대로 둬요. 채우는 자리는 열세 개예요. Biv의 계획 실행과 작업 실행이 쓰는 `plan`과 `work`, 그리고 Biv가 긴 작업에서 부르는 `review`, `light`, `consult`, `engineering`, `frontend`, `design`, `repair`, `documents`, `research`, `explore`, `visual-check`예요. 자리마다 Claude 모델과 GPT 모델을 짝지어 두고, `switch_at_percent`는 20, `stop_at_percent`는 3이에요.

`biv-core models slots`는 자리를 JSON으로 출력해요. `biv-core models slots set`은 표준 입력으로 받은 JSON으로 자리 전체를 바꿔요. 아래 예는 setup이 고르는 모델로 자리 세 개를 정해요.

```sh
biv-core models slots set <<'EOF'
{"slots": [
  {"name": "plan",
   "primary": {"provider": "anthropic", "auth": "oauth", "model": "claude-opus-5-5", "effort": "xhigh"},
   "fallback": {"provider": "openai", "auth": "oauth", "model": "gpt-6.3-astra", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3},
  {"name": "work",
   "primary": {"provider": "openai", "auth": "oauth", "model": "gpt-6.2-sol", "effort": "xhigh"},
   "fallback": {"provider": "anthropic", "auth": "oauth", "model": "claude-sonnet-5-5", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3},
  {"name": "frontend",
   "primary": {"provider": "anthropic", "auth": "oauth", "model": "claude-sonnet-5-5", "effort": "max"},
   "fallback": {"provider": "openai", "auth": "oauth", "model": "gpt-6.2-sol", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3}
]}
EOF
```

`effort`와 `fallback`은 넣지 않아도 돼요. 자리는 16개까지 둘 수 있고, 이름은 영어 소문자, 숫자, `-`, `_`로 32자까지 쓰며 영어 소문자로 시작해요. Biv Core는 이름만 알고, 각 자리를 무엇에 쓸지는 클라이언트가 정해요. 자세한 내용은 [최신 모델 목록](docs/model-catalog.md#model-slots)에 있어요.

`set`은 자리 전체를 바꾸므로, 자리 하나를 고치려면 목록을 출력해 고친 뒤 다시 넣어요.

```sh
biv-core models slots > slots.json
# slots.json을 고친 뒤:
biv-core models slots set < slots.json
```

## 클라이언트 연결

클라이언트는 저마다 받은 접속 키로 비공개 소켓에 연결해요. 접속 키에는 그 클라이언트가 할 수 있는 일(읽기, 작업 제출, 파일 쓰기, 명령 실행, 메모리 등)과 일할 수 있는 폴더가 담겨요. setup이 만든 Biv의 접속 키는 모든 폴더에서 쓸 수 있고, 다른 클라이언트는 등록할 때 정한 폴더에서만 일해요. 접속 키는 최대 30일까지 유효해요. 남은 기간이 7일 이내가 되면 Biv를 다음에 시작할 때나 `biv setup`을 실행할 때 Biv의 접속 키를 새로 받아요. 자세한 내용은 [코어·클라이언트 계약](docs/core-contract.md)과 [공유 런타임](docs/shared-runtime.md)에 있어요.

## 보안

자세한 내용과 신고 방법은 [SECURITY.md](SECURITY.md)에 있어요.

도구는 클라이언트가 받은 권한으로 이 컴퓨터에서 실행되며, 운영체제 격리(샌드박스)는 없어요. Biv Core는 모델의 도구 호출마다 실행 전에 한 번 더 읽어 봐요.

| | 범위 |
|---|---|
| **항상 거절** | `/`·홈 폴더·홈 바로 아래 폴더·최상위 시스템 폴더를 지우는 재귀 `rm`이나 `find -delete`, 디스크 지우기, `sudo`·`su`·`doas`, 강제 푸시, 시스템 종료와 재시동, `security`로 키체인 항목을 지우거나 키체인 암호를 출력하기, Biv Core 자신의 자격 증명이나 제어 폴더를 가리키는 명령, 모델 작업 공간으로 쓰는 `/`(`409 workspace_too_broad`) |
| **한 번 확인**(`approval_policy: "guarded"`) | git으로 되돌릴 수 없는 것을 지우는 재귀 삭제, 작업 공간 밖의 모든 삭제, 커밋하지 않은 변경 버리기, 작업 공간 밖 파일 덮어쓰기나 그 권한 바꾸기, 셸 시작 파일 바꾸기와 작업 예약, `git push`, 패키지·이미지·릴리스 게시, 배포, 데이터 내보내기(본문이 있는 요청, 풀 리퀘스트나 이슈 변경, 메일), 비밀 파일 읽기나 바꾸기, 내려받은 스크립트를 셸에 바로 넣어 실행하기 |
| **실행 뒤 기록** | 네트워크 접속, 소프트웨어 설치, 작업 공간 밖 새 파일, 로컬 git 변경, 남겨 둔 프로세스, 안을 볼 수 없는 스크립트 |
| **보지 못함** | 스크립트, `make`·`npm run` 대상, `python -c` 같은 인라인 프로그램이 안에서 하는 일 |

- `guarded`에서 확인을 받는 호출은 그 호출 하나에 묶인 결정을 한 번 기다리며, 허락한 뒤 호출 대상이 바뀌면 아무것도 실행하지 않아요. 지켜보는 사람이 없는 작업(`unattended: true`)과 에이전트 클라이언트가 맡긴 작업은 승인을 기다리지 않아요. 위험한 호출은 `needs_owner`로 거절되고 실행은 이어져요. Biv Core가 분류한 호출은 `action_classified`로 기록해요. 자세한 내용은 [동작별 결정](docs/action-approvals.md#guarded-actions)에 있어요.
- 모델의 파일 도구는 작업 공간 안에 있더라도 Biv Core의 데이터 폴더를 읽거나 쓰지 않아요.
- 이 검사는 호출의 모양, 곧 명령과 그 명령이 가리키는 경로만 읽으며, 모델이 실행 중인 셸에 입력하는 내용도 같은 방식으로 읽어요. 모델의 실수는 막지만 보안 경계는 아니에요.
- 내 사용자로 실행되는 프로그램 가운데 데이터 폴더를 읽을 수 있는 것은 관리자처럼 행동할 수 있어요. 소켓은 클라이언트끼리 나눌 뿐, 사용자끼리 나누지는 않아요.
- 자격 증명은 데이터 폴더의 키 파일로 AES-GCM 암호화해 보관해요.

## 문서

한국어 문서는 루트 [README.ko.md](../README.ko.md)와 이 [core/README.ko.md](README.ko.md)를 제공해요. docs/ 아래 상세 문서는 영어로 되어 있어요.

- **시작:** [운영](docs/operations.md) · [코어·클라이언트 계약](docs/core-contract.md) · [공유 런타임과 클라이언트 권한](docs/shared-runtime.md)
- **계정과 모델:** [인증](docs/auth-control.md) · [모델과 한도](docs/models.md) · [최신 모델 목록](docs/model-catalog.md) · [복구와 OAuth 갱신](docs/recovery.md)
- **실행:** [컨텍스트와 압축](docs/context-management.md) · [실행 지침과 프로세스](docs/runtime-control.md) · [목표](docs/goal-driver.md) · [의도](docs/intents.md) · [하위 실행과 팀](docs/delegation.md) · [작업 그래프](docs/graphs.md) · [후속 작업 대기열](docs/follow-up-queue.md) · [포크](docs/forks.md) · [세션 내보내기](docs/session-export.md) · [세션 이름표](docs/session-labels.md) · [질문](docs/questions.md) · [제안 보고서](docs/proposals.md) · [동작별 결정](docs/action-approvals.md) · [검토와 수락](docs/review.md)
- **도구:** [조사](docs/research.md) · [코드 인텔리전스](docs/code-intelligence.md) · [LSP 편집](docs/lsp-edits.md) · [스킬](docs/skills.md) · [메모리](docs/memory.md) · [모델 입력](docs/model-inputs.md) · [초안과 편집기](docs/drafts-editor.md) · [비공개 터미널 입력](docs/secret-inputs.md) · [외부 도구와 지출](docs/extensions.md)
- **살펴보기:** [사용량과 컴퓨터 관측](docs/observations.md) · [진단](docs/diagnostics.md) · [SSH 원격 코어](docs/remote.md)

## 소스에서 빌드

```sh
git clone https://github.com/bivlabs/biv
cd biv/core
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m $(go list ./... | grep -v '/internal/core$')
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^Test[A-G]' ./internal/core/
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^(Test[^A-G]|Example|Fuzz)' ./internal/core/
GOWORK=off go vet ./...
gofmt -l .
GOWORK=off go build -o bin/biv-core ./cmd/biv-core
```

테스트는 어느 테스트 바이너리도 20분 제한에 가까워지지 않도록 세 명령으로 나눠 실행하며, 셋을 합치면 모든 테스트를 덮어요. CI에서도 macOS에서 같은 검사를 실행해요.

## 라이선스와 기여

Biv Core는 [Apache License 2.0](LICENSE.md)을 따라요. Copyright (c) 2026 DoYeon Kim. 라이선스 조건에 따라 상업적 이용, 수정과 재배포가 허용돼요. 외부 구성 요소는 각자의 라이선스를 따르며, PDFium과 H.265 고지와 함께 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)에 있어요.

이 프로젝트는 풀 리퀘스트 대신 이슈만 받아요. [CONTRIBUTING.md](CONTRIBUTING.md)를 봐 주세요. 보안 문제는 [SECURITY.md](SECURITY.md)에 적힌 대로 비공개로 알려 주세요.

Biv Core는 독립 프로젝트이며 OpenAI나 Anthropic과 관계가 없어요. ChatGPT와 Codex는 OpenAI의 상표이고, Claude와 Claude Code는 Anthropic의 상표예요.
